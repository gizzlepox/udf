package udf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/udftest"
)

// Fuzz contract of design 8 and 11.4.
const (
	fuzzWatchdog  = 2 * time.Second // per input; panics and timeouts fail
	fuzzMaxWalk   = 10000           // entries visited per input
	fuzzReadBytes = 4096            // bytes read at the start and at the end of each file
)

// errWalkLimit stops a walk after fuzzMaxWalk entries.
var errWalkLimit = errors.New("walk limit reached")

// acceptable reports whether err satisfies the error contract of design 8:
// nil, ErrCorrupt, ErrNotUDF, an *UnsupportedError, or an *fs.PathError
// around fs.ErrNotExist, fs.ErrInvalid, fs.ErrClosed or io.EOF.
func acceptable(err error) bool {
	if err == nil || errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotUDF) {
		return true
	}
	var ue *UnsupportedError
	if errors.As(err, &ue) {
		return true
	}
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return false
	}
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) ||
		errors.Is(err, fs.ErrClosed) || errors.Is(err, io.EOF)
}

// exercise opens fsys input, walks at most 10000 entries, reads the first and
// last 4 KiB of every regular file, and returns the first unacceptable error.
// Symbolic links are read with ReadLink and followed with Stat. ReadFile is
// never called: it allocates the recorded size (design 7, decision 10).
func exercise(r io.ReaderAt, size int64) error {
	_, err := exerciseCount(r, size)
	return err
}

// reach counts what one exercise run covered.
type reach struct {
	entries int   // entries the walk visited
	bytes   int64 // bytes ReadAt returned from regular files
}

// exerciseCount is exercise, also returning what the run reached so a test
// can tell a vacuous run from a real one.
func exerciseCount(r io.ReaderAt, size int64) (reach, error) {
	var rc reach
	fsys, err := Open(r, size)
	if err != nil {
		if acceptable(err) {
			return rc, nil
		}
		return rc, fmt.Errorf("Open: %w", err)
	}
	_ = fsys.VolumeInfo()
	err = fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if acceptable(walkErr) {
				return nil
			}
			return fmt.Errorf("walk %q: %w", name, walkErr)
		}
		rc.entries++
		if rc.entries > fuzzMaxWalk {
			return errWalkLimit
		}
		if !fs.ValidPath(name) {
			return fmt.Errorf("walk yields invalid path %q", name)
		}
		switch {
		case d.IsDir():
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			return exerciseLink(fsys, name)
		}
		info, err := d.Info()
		if err != nil {
			if acceptable(err) {
				return nil
			}
			return fmt.Errorf("info %q: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		n, err := exerciseFile(fsys, name, info.Size())
		rc.bytes += n
		return err
	})
	if err == nil || errors.Is(err, errWalkLimit) {
		return rc, nil
	}
	return rc, err
}

// exerciseLink reads the link name and resolves it.
func exerciseLink(fsys *FS, name string) error {
	if _, err := fsys.ReadLink(name); !acceptable(err) {
		return fmt.Errorf("ReadLink %q: %w", name, err)
	}
	if _, err := fsys.Stat(name); !acceptable(err) {
		return fmt.Errorf("Stat %q: %w", name, err)
	}
	return nil
}

// exerciseFile reads the first and last fuzzReadBytes of the file name of
// the given size through Open and ReadAt and returns the bytes read.
func exerciseFile(fsys *FS, name string, size int64) (int64, error) {
	if size < 0 {
		return 0, fmt.Errorf("%q has size %d", name, size)
	}
	f, err := fsys.Open(name)
	if err != nil {
		if acceptable(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("open %q: %w", name, err)
	}
	defer f.Close()
	ra, ok := f.(io.ReaderAt)
	if !ok {
		return 0, fmt.Errorf("%q does not implement io.ReaderAt", name)
	}
	n := min(size, fuzzReadBytes)
	buf := make([]byte, n)
	var read int64
	for _, off := range []int64{0, size - n} {
		got, err := ra.ReadAt(buf, off)
		read += int64(got)
		switch {
		case err == nil || err == io.EOF:
			if got != len(buf) {
				return read, fmt.Errorf("ReadAt %q at %d: %d of %d bytes inside size %d without an error",
					name, off, got, len(buf), size)
			}
		case !acceptable(err):
			return read, fmt.Errorf("ReadAt %q at %d: %w", name, off, err)
		}
	}
	return read, nil
}

// watchdog runs fn and fails the run if it takes longer than d (2 s). fn
// runs on another goroutine and must not touch t: it returns its failure,
// which watchdog reports. A panic in fn fails the run with its stack; on a
// timeout the stacks of all goroutines are logged to show where fn hangs,
// and fn, still running, can no longer report into a finished test.
func watchdog(t *testing.T, d time.Duration, fn func() error) { //nolint:unparam // d is part of the design 11.4 interface
	t.Helper()
	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				buf := make([]byte, 64<<10)
				done <- fmt.Errorf("panic: %v\n%s", p, buf[:runtime.Stack(buf, false)])
			}
		}()
		done <- fn()
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-timer.C:
		buf := make([]byte, 1<<20)
		t.Fatalf("exceeded the %v watchdog\n%s", d, buf[:runtime.Stack(buf, true)])
	}
}

// truncated presents the first size bytes of r.
type truncated struct {
	r    io.ReaderAt
	size int64
}

func (t truncated) ReadAt(p []byte, off int64) (int, error) {
	if off >= t.size {
		return 0, io.EOF
	}
	short := int64(len(p)) > t.size-off
	if short {
		p = p[:t.size-off]
	}
	n, err := t.r.ReadAt(p, off)
	if err == nil && short {
		err = io.EOF
	}
	return n, err
}

// fuzzFixtures loads the skeleton fixtures once; tests and fuzz workers
// share them and never write to them.
var fuzzFixtures = sync.OnceValues(func() ([]*skel.Image, error) {
	ims := make([]*skel.Image, len(fixtureNames))
	for i, name := range fixtureNames {
		im, err := skel.Load(filepath.Join("testdata", "fixtures", name+".skel.gz"))
		if err != nil {
			return nil, fmt.Errorf("fixture %s: %w", name, err)
		}
		ims[i] = im
	}
	return ims, nil
})

// storedSectors returns the stored sectors of im in ascending order.
func storedSectors(im *skel.Image) []uint64 {
	s := make([]uint64, 0, len(im.Stored))
	for n := range im.Stored {
		s = append(s, n)
	}
	slices.Sort(s)
	return s
}

// shallowCopy returns a copy of im sharing the sector buffers.
func shallowCopy(im *skel.Image) *skel.Image {
	c := &skel.Image{Size: im.Size, Stored: make(map[uint64][]byte, len(im.Stored)), Stamps: im.Stamps}
	for n, b := range im.Stored {
		c.Stored[n] = b
	}
	return c
}

// patchFixtures applies a patch script to copies of the fixtures: records
// {u8 fixture index, u16 stored sector index, u16 offset, u8 length,
// length bytes}, little endian. Indexes and offsets wrap; a write is cut at
// the end of its sector; an incomplete record ends the script. It returns
// the patched fixtures, or fixture 0 unchanged when the script patches none.
func patchFixtures(fixtures []*skel.Image, script []byte) []*skel.Image {
	type patched struct {
		im      *skel.Image
		sectors []uint64
		owned   map[uint64]bool
	}
	var order []int
	byIndex := map[int]*patched{}
	for len(script) >= 6 {
		fi := int(script[0]) % len(fixtures)
		si := int(binary.LittleEndian.Uint16(script[1:]))
		off := int(binary.LittleEndian.Uint16(script[3:])) % sectorSize
		length := int(script[5])
		script = script[6:]
		if length > len(script) {
			break
		}
		data := script[:length]
		script = script[length:]
		p := byIndex[fi]
		if p == nil {
			p = &patched{im: shallowCopy(fixtures[fi]), sectors: storedSectors(fixtures[fi]), owned: map[uint64]bool{}}
			byIndex[fi] = p
			order = append(order, fi)
		}
		n := p.sectors[si%len(p.sectors)]
		if !p.owned[n] {
			p.im.Stored[n] = slices.Clone(p.im.Stored[n])
			p.owned[n] = true
		}
		copy(p.im.Stored[n][off:], data)
	}
	if len(order) == 0 {
		return fixtures[:1]
	}
	out := make([]*skel.Image, len(order))
	for i, fi := range order {
		out[i] = byIndex[fi].im
	}
	return out
}

// buildBytes builds spec and returns the image bytes.
func buildBytes(tb testing.TB, spec udftest.Spec) []byte {
	tb.Helper()
	im, _, err := udftest.Build(spec)
	if err != nil {
		tb.Fatalf("Build: %v", err)
	}
	return imageBytes(tb, im)
}

// fuzzTree is a small tree that reaches every kind of entry and allocation
// the builder records.
func fuzzTree() udftest.Dir {
	data := bytes.Repeat([]byte("udf fuzz "), 1000)
	return udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "plain.txt", Data: []byte("plain")},
		udftest.File{Name: "embedded", Data: []byte("embedded data"), Form: udftest.FormEmbedded},
		udftest.File{Name: "long", Data: data, Form: udftest.FormLong, ExtentBytes: 2048},
		udftest.File{Name: "ext", Data: data, Form: udftest.FormExt, ExtentBytes: 4096},
		udftest.File{Name: "aed", Data: data, ExtentBytes: 2048, AEDEvery: 2},
		udftest.File{Name: "chain", Data: []byte("current"), Strategy4096: 2},
		udftest.File{Name: "sparse", Size: 8192, Sparse: []udftest.Range{{Off: 2048, Len: 4096}}},
		udftest.File{Name: "sparse1", Size: 8192, Sparse: []udftest.Range{{Off: 0, Len: 2048}}, SparseType: 1},
		udftest.File{Name: "gone", Deleted: true},
		udftest.File{Name: "hidden", Hidden: true, Data: []byte("h")},
		udftest.File{Name: "café \U0001F600", NameID: 16, Data: []byte("utf16")},
		udftest.File{Name: "bad", NameBytes: []byte{8, 'a', '/', 'b'}, Data: []byte("translated")},
		udftest.File{Name: "fifo", FileType: 9},
		udftest.File{Name: "rt", FileType: 249, Data: []byte("rt")},
		udftest.Symlink{Name: "link", Components: []udftest.PathComponent{{Type: 5, Name: "plain.txt"}}},
		udftest.Symlink{Name: "loop", Components: []udftest.PathComponent{{Type: 5, Name: "loop"}}},
		udftest.Symlink{Name: "up", Components: []udftest.PathComponent{{Type: 3}, {Type: 5, Name: "sub"}}},
		udftest.Dir{Name: "sub", Children: []udftest.Node{
			udftest.File{Name: "f", Data: []byte("f")},
			udftest.Dir{Name: "emb", Embedded: true, Children: []udftest.Node{udftest.File{Name: "e"}}},
		}},
		udftest.Dir{Name: "blocks", FIDsPerBlockLimit: 2, ExtentBlocks: 1, Children: []udftest.Node{
			udftest.File{Name: "a"}, udftest.File{Name: "b"}, udftest.File{Name: "c"}, udftest.File{Name: "d"},
		}},
	}}
}

// fuzzSpecs are the synthetic seeds: every Spec option of the builder.
func fuzzSpecs() []udftest.Spec {
	small := udftest.Dir{Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("data")}}}
	return []udftest.Spec{
		{Root: small},
		{Root: fuzzTree()},
		{Root: fuzzTree(), Metadata: true},
		{Root: small, Revision: 0x0102},
		{Root: small, Revision: 0x0150},
		{Root: small, Revision: 0x0200},
		{Root: small, Revision: 0x0201},
		{Root: small, Revision: 0x0260},
		{Root: small, Metadata: true, DuplicateMetadata: true},
		{Root: small, Metadata: true, MetadataExtents: 2, MetadataNotAllocated: 32},
		{Root: small, Bridge: true},
		{Root: small, ReserveVDS: udftest.ReserveHigh},
		{Root: small, ReserveVDS: udftest.ReserveNone},
		{Root: small, Anchors: udftest.Anchor256 | udftest.AnchorN256 | udftest.AnchorN},
		{Root: small, Anchors: udftest.AnchorN},
		{Root: small, TagVersion: 2},
		{Root: small, ExtraMaps: []udftest.RawMap{{Type: 2, Body: make([]byte, 62)}}},
		{FileSets: []udftest.FileSet{{Root: small}, {Number: 1, DescNumber: 1, Root: small}}},
	}
}

// winisoSeed builds an image with two winiso quirks (design 3.3): the
// root's parent FID names the root itself (quirk 8), and its Descriptor CRC
// Length leaves out the padding (quirk 1).
func winisoSeed(tb testing.TB) []byte {
	tb.Helper()
	im, lay, err := udftest.Build(udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "f", NameID: 16, Data: []byte("data")},
	}}})
	if err != nil {
		tb.Fatalf("Build: %v", err)
	}
	root := lay.Entries["."]
	sector := root.DataSectors[0]
	fid := im.Sector(sector)
	binary.LittleEndian.PutUint32(fid[24:], root.Block) // ICB of the parent FID (4/14.4.5)
	binary.LittleEndian.PutUint16(fid[28:], root.Partition)
	binary.LittleEndian.PutUint16(fid[10:], 38-16) // 38 + L_IU 0 + L_FI 0, without padding
	im.SetSector(sector, fid)
	im.Retag(sector, 0)
	return imageBytes(tb, im)
}

func FuzzOpenSynthetic(f *testing.F) {
	specs := fuzzSpecs()
	for i := range specs {
		f.Add(buildBytes(f, specs[i]))
	}
	f.Add(winisoSeed(f))
	f.Fuzz(func(t *testing.T, data []byte) {
		watchdog(t, fuzzWatchdog, func() error {
			return exercise(bytes.NewReader(data), int64(len(data)))
		})
	})
}

func FuzzOpenSkeleton(f *testing.F) {
	fixtures, err := fuzzFixtures()
	if err != nil {
		f.Fatal(err)
	}
	for i, im := range fixtures {
		f.Add([]byte{byte(i), 0, 0, 0, 0, 0}) // unmodified
		// Flip the Tag Identifier of the first anchor (sector 256).
		if si, ok := slices.BinarySearch(storedSectors(im), 256); ok {
			f.Add([]byte{byte(i), byte(si), byte(si >> 8), 0, 0, 1, im.Stored[256][0] ^ 0xff})
		}
	}
	f.Fuzz(func(t *testing.T, script []byte) {
		for _, im := range patchFixtures(fixtures, script) {
			watchdog(t, fuzzWatchdog, func() error {
				return exercise(im, im.Size)
			})
		}
	})
}

func TestAcceptable_Table(t *testing.T) {
	pathErr := func(err error) error { return &fs.PathError{Op: "open", Path: "f", Err: err} }
	corrupt := &CorruptError{Structure: "File Entry", Section: "ECMA-167 4/14.9", Offset: -1, Reason: "test"}
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, true},
		{"ErrCorrupt", ErrCorrupt, true},
		{"CorruptError", corrupt, true},
		{"CorruptError EOF", &CorruptError{Reason: "short", Err: io.ErrUnexpectedEOF}, true},
		{"wrapped CorruptError", fmt.Errorf("context: %w", corrupt), true},
		{"ErrNotUDF", ErrNotUDF, true},
		{"UnsupportedError", &UnsupportedError{Feature: "virtual partition"}, true},
		{"path corrupt", pathErr(corrupt), true},
		{"path unsupported", pathErr(&UnsupportedError{Feature: "real-time file"}), true},
		{"path not exist", pathErr(fs.ErrNotExist), true},
		{"path invalid", pathErr(fs.ErrInvalid), true},
		{"path closed", pathErr(fs.ErrClosed), true},
		{"path EOF", pathErr(io.EOF), true},
		{"bare not exist", fs.ErrNotExist, false},
		{"bare unexpected EOF", io.ErrUnexpectedEOF, false},
		{"path unexpected EOF", pathErr(io.ErrUnexpectedEOF), false},
		{"path other", pathErr(errors.New("other")), false},
		{"reader error", fmt.Errorf("udf: read at 0: %w", errors.New("device")), false},
	} {
		if got := acceptable(tt.err); got != tt.want {
			t.Errorf("%s: acceptable(%v) = %t, want %t", tt.name, tt.err, got, tt.want)
		}
	}
}

// TestExercise_Reaches guards the harness against vacuous runs: on the
// unmodified fixtures and the synthetic tree, exercise must walk entries and
// read file bytes, or every fuzz target would pass without testing reads.
func TestExercise_Reaches(t *testing.T) {
	const minEntries, minBytes = 10, 16 << 10
	fixtures, err := fuzzFixtures()
	if err != nil {
		t.Fatal(err)
	}
	type input struct {
		name string
		r    io.ReaderAt
		size int64
	}
	inputs := make([]input, 0, len(fixtures)+2)
	for i, im := range fixtures {
		inputs = append(inputs, input{fixtureNames[i], im, im.Size})
	}
	for _, metadata := range []bool{false, true} {
		data := buildBytes(t, udftest.Spec{Root: fuzzTree(), Metadata: metadata})
		inputs = append(inputs, input{fmt.Sprintf("fuzzTree metadata=%t", metadata), bytes.NewReader(data), int64(len(data))})
	}
	for _, in := range inputs {
		rc, err := exerciseCount(in.r, in.size)
		if err != nil {
			t.Errorf("%s: %v", in.name, err)
			continue
		}
		if rc.entries < minEntries || rc.bytes < minBytes {
			t.Errorf("%s: walked %d entries and read %d bytes, want at least %d and %d",
				in.name, rc.entries, rc.bytes, minEntries, minBytes)
		}
	}
}

// truncationPoints returns at least 64 image sizes to cut im at: 64 evenly
// spread sector counts, the start and the middle of every stored sector
// (VRS, VDS, anchors, LVID, metadata file, directories and entries), and
// one sector either side of each partition end.
func truncationPoints(im *skel.Image) []int64 {
	sectors := uint64(im.Size / sectorSize)
	cuts := map[int64]bool{}
	for i := range uint64(64) {
		cuts[int64(i*sectors/64)*sectorSize] = true
	}
	for _, n := range storedSectors(im) {
		cuts[int64(n)*sectorSize] = true
		cuts[int64(n)*sectorSize+sectorSize/2] = true
		if pd, err := desc.ParsePD(im.Stored[n], uint32(n)); err == nil {
			end := int64(pd.Start) + int64(pd.Length)
			for _, s := range []int64{end - 1, end, end + 1} {
				cuts[s*sectorSize] = true
			}
		}
	}
	out := make([]int64, 0, len(cuts))
	for c := range cuts {
		if c > 0 && c < im.Size {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

func TestOpen_TruncatedEverySector(t *testing.T) {
	fixtures, err := fuzzFixtures()
	if err != nil {
		t.Fatal(err)
	}
	for i, im := range fixtures {
		t.Run(fixtureNames[i], func(t *testing.T) {
			cuts := truncationPoints(im)
			if len(cuts) < 64 {
				t.Fatalf("%d truncation points, want at least 64", len(cuts))
			}
			for _, cut := range cuts {
				watchdog(t, fuzzWatchdog, func() error {
					if err := exercise(truncated{im, cut}, cut); err != nil {
						return fmt.Errorf("cut at %d: %w", cut, err)
					}
					return nil
				})
			}
		})
	}
}

func TestOpen_ZeroedEachStoredSector(t *testing.T) {
	fixtures, err := fuzzFixtures()
	if err != nil {
		t.Fatal(err)
	}
	zero := make([]byte, sectorSize)
	for i, im := range fixtures {
		t.Run(fixtureNames[i], func(t *testing.T) {
			c := shallowCopy(im)
			for _, n := range storedSectors(im) {
				c.Stored[n] = zero
				watchdog(t, fuzzWatchdog, func() error {
					if err := exercise(c, c.Size); err != nil {
						return fmt.Errorf("sector %d zeroed: %w", n, err)
					}
					return nil
				})
				c.Stored[n] = im.Stored[n]
			}
		})
	}
}
