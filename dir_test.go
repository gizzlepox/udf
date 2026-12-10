package udf

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/gizzlepox/udf/internal/crc"
	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udftest"
)

// Byte positions in a File Set Descriptor (ECMA-167 figure 4/9) and in a
// descriptor tag (figure 3/2), and the length of a FID without padding
// when L_IU and L_FI are 0 (figure 4/12).
const (
	tagCRCLength = 10
	tagLocation  = 12
	fsdNumber    = 40
	fsdDescNum   = 44
	fsdRoot      = 400
	fsdNext      = 448
	fidMin       = 38
)

// mustFileSet is readFileSet that fails the test on an error.
func mustFileSet(t *testing.T, s *space) desc.FSD {
	t.Helper()
	fsd, err := s.readFileSet()
	if err != nil {
		t.Fatalf("readFileSet: %v", err)
	}
	return fsd
}

// mustDir is readDirectory that fails the test on an error.
func mustDir(t *testing.T, s *space, e *entry) *directory {
	t.Helper()
	d, err := s.readDirectory(e)
	if err != nil {
		t.Fatalf("readDirectory: %v", err)
	}
	return d
}

// rootEntry reads the root directory entry of the default file set.
func rootEntry(t *testing.T, s *space) *entry {
	t.Helper()
	return mustEntry(t, s, mustFileSet(t, s).Root)
}

// dirAt reads the directory at path of a builder layout (ECMA-167 4/8.6).
func dirAt(t *testing.T, s *space, lay *udftest.Layout, path string) (*directory, error) {
	t.Helper()
	loc, ok := lay.Entries[path]
	if !ok {
		t.Fatalf("no entry %q in the layout", path)
	}
	icb := desc.LongAD{Length: sectorSize, Location: desc.LBAddr{Block: loc.Block, Partition: loc.Partition}}
	return s.readDirectory(mustEntry(t, s, icb))
}

// names lists the names of d in FID order.
func names(d *directory) []string {
	out := make([]string, 0, len(d.entries))
	for _, e := range d.entries {
		out = append(out, e.name)
	}
	return out
}

// walkTree lists every path below the root of the default file set of s,
// directories marked by isDir, reading the directories iteratively.
func walkTree(t *testing.T, s *space) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	type item struct {
		path string
		icb  desc.LongAD
	}
	queue := []item{{"", mustFileSet(t, s).Root}}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		d := mustDir(t, s, mustEntry(t, s, it.icb))
		for _, e := range d.entries {
			p := e.name
			if it.path != "" {
				p = it.path + "/" + e.name
			}
			out[p] = e.isDir
			if e.isDir {
				queue = append(queue, item{p, e.icb})
			}
		}
	}
	return out
}

// rawFIDs parses the directory data of e without the directory layer:
// every FID in order, each with the Tag Location of the block holding its
// first byte (ECMA-167 4/7.2.8).
func rawFIDs(t *testing.T, s *space, e *entry) []desc.FID {
	t.Helper()
	data := readAll(t, e, s.vol.rd.r)
	var out []desc.FID
	for o := 0; o < len(data); {
		loc, ok := e.blockAt(int64(o))
		if !ok {
			t.Fatalf("no block for directory byte %d", o)
		}
		f, err := desc.ParseFID(data[o:], loc)
		if err != nil {
			t.Fatalf("FID at byte %d: %v", o, err)
		}
		out = append(out, f)
		o += f.Size
	}
	return out
}

func TestFileSet_Fixtures(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			s := mustSpace(t, im, im.Size)
			fsd := mustFileSet(t, s)
			want := desc.LBAddr{Block: 2, Partition: 0}
			if strings.HasPrefix(name, "bd") {
				want.Partition = 1 // the metadata partition (UDF 2.50 2.2.10)
			}
			if fsd.Root.Location != want || fsd.Root.Length == 0 {
				t.Errorf("root ICB %+v length %d, want %+v", fsd.Root.Location, fsd.Root.Length, want)
			}
			if fsd.FileSetNumber != 0 {
				t.Errorf("file set number %d", fsd.FileSetNumber)
			}
			if e := mustEntry(t, s, fsd.Root); e.fileType != fileTypeDirectory {
				t.Errorf("root file type %d", e.fileType)
			}
		})
	}
}

// fileSetDir is a root directory that holds one file called name.
func fileSetDir(name string) udftest.Dir {
	return udftest.Dir{Children: []udftest.Node{udftest.File{Name: name, Data: []byte(name)}}}
}

func TestFileSet_Multiple(t *testing.T) {
	for _, meta := range []bool{false, true} {
		t.Run(fmt.Sprintf("metadata=%v", meta), func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{Metadata: meta, FileSets: []udftest.FileSet{
				{Number: 0, DescNumber: 0, Root: fileSetDir("a")},
				{Number: 1, DescNumber: 2, Root: fileSetDir("c")},
				{Number: 1, DescNumber: 0, Root: fileSetDir("b")},
			}})
			s := mustSpace(t, im, im.Size())
			fsd := mustFileSet(t, s)
			if fsd.FileSetNumber != 1 || fsd.FileSetDescNumber != 2 {
				t.Fatalf("prevailing default file set %d descriptor %d, want 1 and 2",
					fsd.FileSetNumber, fsd.FileSetDescNumber)
			}
			loc := lay.Entries["1:."]
			if want := (desc.LBAddr{Block: loc.Block, Partition: loc.Partition}); fsd.Root.Location != want {
				t.Fatalf("root %+v, want %+v", fsd.Root.Location, want)
			}
			if got := names(mustDir(t, s, mustEntry(t, s, fsd.Root))); !slices.Equal(got, []string{"c"}) {
				t.Errorf("root lists %q, want [c]", got)
			}
		})
	}
}

// fsdImage is a volume without a metadata partition, with one file set
// and room after its data: blocks from free on are unused.
func fsdImage(t *testing.T) (im *udftest.Image, lay *udftest.Layout, free uint32) {
	t.Helper()
	im, lay = buildImage(t, udftest.Spec{Root: fileSetDir("a"), Sectors: 2048})
	free = lay.PartitionLength - 600
	if lay.Entries["a"].Block >= free {
		t.Fatalf("file data reaches block %d", lay.Entries["a"].Block)
	}
	return im, lay, free
}

// putFSD records at block b of partition 0 a copy of the File Set
// Descriptor of lay with file set number fsn, descriptor number dn and
// Next Extent next (ECMA-167 4/14.1.17; nil for none).
func putFSD(im *udftest.Image, lay *udftest.Layout, b, fsn, dn uint32, next []byte) {
	blk := im.Sector(uint64(lay.PartitionStart) + uint64(lay.FSDBlock))
	binary.LittleEndian.PutUint32(blk[tagLocation:], b)
	binary.LittleEndian.PutUint32(blk[fsdNumber:], fsn)
	binary.LittleEndian.PutUint32(blk[fsdDescNum:], dn)
	clear(blk[fsdNext : fsdNext+16])
	copy(blk[fsdNext:], next)
	n := uint64(lay.PartitionStart) + uint64(b)
	im.SetSector(n, blk)
	im.Retag(n, 0)
}

// nextExtent is a Next Extent long_ad of n blocks at block b of
// partition 0.
func nextExtent(n, b uint32) []byte {
	return udftest.LongAD(n*sectorSize, 0, b, 0)
}

// lvdFileSet is the byte position of the File Set Descriptor extent in
// the Logical Volume Contents Use of a Logical Volume Descriptor (ECMA-167
// figure 3/7, 4/3.1; UDF 2.50 2.2.4.4).
const lvdFileSet = 248

// setFileSetExtent makes the File Set Descriptor extent the Logical Volume
// Descriptors of lay name n blocks long.
func setFileSetExtent(im *udftest.Image, lay *udftest.Layout, n uint32) {
	for _, vds := range []udftest.VDS{lay.MainVDS, lay.ReserveVDS} {
		if vds.LVD != 0 {
			im.Patch(vds.LVD, lvdFileSet, u32(n*sectorSize))
			im.Retag(vds.LVD, 0)
		}
	}
}

// setNext rewrites the Next Extent of the FSD at block b of partition 0.
func setNext(im *udftest.Image, lay *udftest.Layout, b uint32, next []byte) {
	n := uint64(lay.PartitionStart) + uint64(b)
	im.Patch(n, fsdNext, next)
	im.Retag(n, 0)
}

func TestFileSet_NextExtentAndLoop(t *testing.T) {
	t.Run("next extent", func(t *testing.T) {
		im, lay, x := fsdImage(t)
		putFSD(im, lay, x, 1, 0, nil)
		setNext(im, lay, lay.FSDBlock, nextExtent(1, x))
		fsd := mustFileSet(t, mustSpace(t, im, im.Size()))
		if fsd.FileSetNumber != 1 || fsd.Tag.Location != x {
			t.Errorf("file set %d at block %d, want 1 at %d", fsd.FileSetNumber, fsd.Tag.Location, x)
		}
	})
	loop := func(t *testing.T, prepare func(im *udftest.Image, lay *udftest.Layout, x uint32)) {
		t.Helper()
		im, lay, x := fsdImage(t)
		prepare(im, lay, x)
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		ce := wantCorrupt(t, err)
		if ce.Section != "ECMA-167 4/8.3.1" || !strings.Contains(ce.Reason, "loop") {
			t.Errorf("error %v, want a loop at ECMA-167 4/8.3.1", err)
		}
	}
	t.Run("loop to the first extent", func(t *testing.T) {
		loop(t, func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x, 1, 0, nextExtent(1, lay.FSDBlock))
			setNext(im, lay, lay.FSDBlock, nextExtent(1, x))
		})
	})
	t.Run("loop to itself", func(t *testing.T) {
		loop(t, func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x, 1, 0, nextExtent(1, x))
			setNext(im, lay, lay.FSDBlock, nextExtent(1, x))
		})
	})
	t.Run("loop into an extent", func(t *testing.T) {
		loop(t, func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x, 1, 0, nil)
			putFSD(im, lay, x+1, 1, 1, nextExtent(1, x))
			setNext(im, lay, lay.FSDBlock, nextExtent(2, x))
		})
	})
	// chain links the FSD of lay and k more, one extent each, from block x.
	chain := func(im *udftest.Image, lay *udftest.Layout, x uint32, k int) {
		setNext(im, lay, lay.FSDBlock, nextExtent(1, x))
		for i := range uint32(k) {
			var next []byte
			if int(i) < k-1 {
				next = nextExtent(1, x+i+1)
			}
			putFSD(im, lay, x+i, 0, i+1, next)
		}
	}
	t.Run("extent limit", func(t *testing.T) {
		im, lay, x := fsdImage(t)
		chain(im, lay, x, maxFSDExtents-1)
		fsd := mustFileSet(t, mustSpace(t, im, im.Size()))
		if fsd.FileSetDescNumber != maxFSDExtents-1 {
			t.Errorf("descriptor number %d, want %d", fsd.FileSetDescNumber, maxFSDExtents-1)
		}
		im, lay, x = fsdImage(t)
		chain(im, lay, x, maxFSDExtents)
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("error %v, want limit", err)
		}
	})
	// run records k FSDs in one extent from block x after the FSD of lay.
	run := func(im *udftest.Image, lay *udftest.Layout, x uint32, k int) {
		setNext(im, lay, lay.FSDBlock, nextExtent(uint32(k), x))
		for i := range uint32(k) {
			putFSD(im, lay, x+i, 0, i+1, nil)
		}
	}
	t.Run("descriptor limit", func(t *testing.T) {
		im, lay, x := fsdImage(t)
		run(im, lay, x, maxFileSetDescriptors-1)
		fsd := mustFileSet(t, mustSpace(t, im, im.Size()))
		if fsd.FileSetDescNumber != maxFileSetDescriptors-1 {
			t.Errorf("descriptor number %d, want %d", fsd.FileSetDescNumber, maxFileSetDescriptors-1)
		}
		im, lay, x = fsdImage(t)
		run(im, lay, x, maxFileSetDescriptors)
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("error %v, want limit", err)
		}
	})
}

func TestFileSet_UnrecordedEnds(t *testing.T) {
	// Each case must yield file set 0 or 1; an FSD with file set number 7
	// would prevail if it were read.
	cases := []struct {
		name    string
		prepare func(im *udftest.Image, lay *udftest.Layout, x uint32)
		want    uint32
	}{
		{"unrecorded block", func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x+1, 7, 0, nil)
			setNext(im, lay, lay.FSDBlock, nextExtent(3, x))
		}, 0},
		{"terminating descriptor", func(im *udftest.Image, lay *udftest.Layout, _ uint32) {
			// The extent holds the FSD, the builder's TD and an FSD after it.
			setFileSetExtent(im, lay, 3)
			putFSD(im, lay, lay.FSDBlock+2, 7, 0, nil)
		}, 0},
		{"no terminating descriptor", func(im *udftest.Image, lay *udftest.Layout, _ uint32) {
			// Control for the case above: without the TD the FSD is read.
			setFileSetExtent(im, lay, 3)
			putFSD(im, lay, lay.FSDBlock+1, 0, 1, nil)
			putFSD(im, lay, lay.FSDBlock+2, 7, 0, nil)
		}, 7},
		{"end of extent", func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x, 1, 0, nil)
			putFSD(im, lay, x+1, 7, 0, nil)
			setNext(im, lay, lay.FSDBlock, nextExtent(1, x))
		}, 1},
		{"extent not recorded", func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x, 7, 0, nil)
			setNext(im, lay, lay.FSDBlock, udftest.LongAD(sectorSize, 1, x, 0))
		}, 0},
		{"next extent of length 0", func(im *udftest.Image, lay *udftest.Layout, x uint32) {
			putFSD(im, lay, x, 7, 0, nil)
			setNext(im, lay, lay.FSDBlock, udftest.LongAD(0, 0, x, 0))
			im.SetSector(uint64(lay.PartitionStart)+uint64(lay.FSDBlock)+1, nil) // no TD: the extent goes on
		}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			im, lay, x := fsdImage(t)
			c.prepare(im, lay, x)
			fsd := mustFileSet(t, mustSpace(t, im, im.Size()))
			if fsd.FileSetNumber != c.want {
				t.Errorf("file set %d, want %d", fsd.FileSetNumber, c.want)
			}
		})
	}
	t.Run("no file set descriptor", func(t *testing.T) {
		im, lay, _ := fsdImage(t)
		im.SetSector(uint64(lay.PartitionStart)+uint64(lay.FSDBlock), nil)
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/8.3.1" {
			t.Errorf("error %v, want ECMA-167 4/8.3.1", err)
		}
	})
	t.Run("other descriptor", func(t *testing.T) {
		im, lay, _ := fsdImage(t)
		n := uint64(lay.PartitionStart) + uint64(lay.FSDBlock) + 1
		im.Patch(n, 0, binary.LittleEndian.AppendUint16(nil, desc.TagFID))
		im.Retag(n, 0)
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/8.3.1" {
			t.Errorf("error %v, want ECMA-167 4/8.3.1", err)
		}
	})
	t.Run("damaged descriptor", func(t *testing.T) {
		im, lay, _ := fsdImage(t)
		im.Patch(uint64(lay.PartitionStart)+uint64(lay.FSDBlock), 100, []byte{0xFF})
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/7.2.6" {
			t.Errorf("error %v, want a CRC error", err)
		}
	})
	t.Run("no root directory", func(t *testing.T) {
		im, lay, _ := fsdImage(t)
		n := uint64(lay.PartitionStart) + uint64(lay.FSDBlock)
		im.Patch(n, fsdRoot, make([]byte, 16))
		im.Retag(n, 0)
		_, err := mustSpace(t, im, im.Size()).readFileSet()
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.1.15" {
			t.Errorf("error %v, want ECMA-167 4/14.1.15", err)
		}
	})
}

func TestReadDirectory_FixtureRoots(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			s := mustSpace(t, im, im.Size)
			d := mustDir(t, s, rootEntry(t, s))
			want := []string{"BDMV", "CERTIFICATE"}
			if strings.HasPrefix(name, "dvd") {
				want = []string{"AUDIO_TS", "VIDEO_TS"}
			}
			if got := slices.Sorted(slices.Values(names(d))); !slices.Equal(got, want) {
				t.Errorf("root lists %q, want %q", got, want)
			}
			for _, e := range d.entries {
				if !e.isDir || e.hidden || e.translated {
					t.Errorf("%s: dir %v hidden %v translated %v", e.name, e.isDir, e.hidden, e.translated)
				}
			}
			// The whole tree equals the 7-Zip listing.
			got := walkTree(t, s)
			l := expectedListing(t, name)
			if len(got) != len(l.Entries) {
				t.Errorf("tree has %d paths, listing %d", len(got), len(l.Entries))
			}
			for _, e := range l.Entries {
				if isDir, ok := got[e.Path]; !ok || isDir != e.Dir {
					t.Errorf("%s: found %v dir %v, listing dir %v", e.Path, ok, isDir, e.Dir)
				}
			}
		})
	}
}

func TestReadDirectory_WinisoID16(t *testing.T) {
	const name = "bd250_winiso"
	im := openFixture(t, name)
	s := mustSpace(t, im, im.Size)
	root := rootEntry(t, s)
	for _, f := range rawFIDs(t, s, root) {
		if f.Characteristics&desc.FIDParent == 0 && (len(f.Identifier) == 0 || f.Identifier[0] != 16) {
			t.Fatalf("root FID %q is not recorded with Compression ID 16", f.Identifier)
		}
	}
	got := walkTree(t, s)
	var gotPaths, wantPaths []string
	for p := range got {
		gotPaths = append(gotPaths, p)
	}
	for _, e := range expectedListing(t, name).Entries {
		wantPaths = append(wantPaths, e.Path)
	}
	sort.Strings(gotPaths)
	sort.Strings(wantPaths)
	if !slices.Equal(gotPaths, wantPaths) {
		t.Errorf("paths\n%q\nwant\n%q", gotPaths, wantPaths)
	}
}

func TestReadDirectory_WinisoCRCLength(t *testing.T) {
	im := openFixture(t, "bd250_winiso")
	s := mustSpace(t, im, im.Size)
	short, total := 0, 0
	queue := []desc.LongAD{mustFileSet(t, s).Root}
	for len(queue) > 0 {
		e := mustEntry(t, s, queue[0])
		queue = queue[1:]
		var unpadded int
		for _, f := range rawFIDs(t, s, e) {
			total++
			n := fidMin + len(f.ImplUse) + len(f.Identifier)
			if int(f.Tag.CRCLength) == n-16 && n != f.Size {
				unpadded++
			}
		}
		short += unpadded
		d, err := s.readDirectory(e)
		if err != nil {
			t.Fatalf("directory with %d unpadded CRC lengths: %v", unpadded, err)
		}
		for _, c := range d.entries {
			if c.isDir {
				queue = append(queue, c.icb)
			}
		}
	}
	if short == 0 {
		t.Fatalf("no FID of %d records a CRC length without the padding", total)
	}
	t.Logf("%d of %d FIDs record the CRC length without the padding", short, total)
}

// smallDir is a volume without a metadata partition whose root holds the
// files named.
func smallDir(t *testing.T, files ...string) (*udftest.Image, *udftest.Layout, *space) {
	t.Helper()
	root := udftest.Dir{}
	for _, n := range files {
		root.Children = append(root.Children, udftest.File{Name: n, Data: []byte(n)})
	}
	im, lay := buildImage(t, udftest.Spec{Root: root})
	return im, lay, mustSpace(t, im, im.Size())
}

// rootFIDOffset is the byte offset in the root directory data of the FID
// of child i (0 is the first child after the parent FID) in a directory of
// files named by names, packed without Implementation Use (ECMA-167
// 4/14.4.9).
func rootFIDOffset(names []string, i int) int {
	off := 40 // parent FID
	for _, n := range names[:i] {
		off += (fidMin + 1 + len(n) + 3) &^ 3
	}
	return off
}

func TestReadDirectory_CRCLengthTooLong(t *testing.T) {
	files := []string{"one", "two"}
	set := func(im *udftest.Image, lay *udftest.Layout, crcLen int) {
		n := lay.Entries["."].DataSectors[0]
		off := rootFIDOffset(files, 0)
		im.Patch(n, off+tagCRCLength, []byte{byte(crcLen), byte(crcLen >> 8)})
		im.Retag(n, off)
	}
	size := (fidMin + 1 + 3 + 3) &^ 3 // FID of "one"
	t.Run("unpadded accepted", func(t *testing.T) {
		im, lay, _ := smallDir(t, files...)
		set(im, lay, fidMin+1+3-16)
		s := mustSpace(t, im, im.Size())
		if got := names(mustDir(t, s, rootEntry(t, s))); !slices.Equal(got, files) {
			t.Errorf("names %q", got)
		}
	})
	t.Run("whole descriptor accepted", func(t *testing.T) {
		im, lay, _ := smallDir(t, files...)
		set(im, lay, size-16)
		s := mustSpace(t, im, im.Size())
		mustDir(t, s, rootEntry(t, s))
	})
	t.Run("past the descriptor rejected", func(t *testing.T) {
		im, lay, _ := smallDir(t, files...)
		set(im, lay, size-16+4) // the CRC itself is right
		s := mustSpace(t, im, im.Size())
		_, err := s.readDirectory(rootEntry(t, s))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/7.2.6" || ce.Offset < 0 {
			t.Errorf("error %v, want ECMA-167 4/7.2.6 with an offset", err)
		}
	})
}

// manyNames returns n distinct names of length 12.
func manyNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("file%08d", i)
	}
	return out
}

func TestReadDirectory_SpansBlocks(t *testing.T) {
	files := manyNames(120) // 52-byte FIDs: about 6 KiB of directory data
	for _, meta := range []bool{false, true} {
		for _, extentBlocks := range []int{0, 1} {
			t.Run(fmt.Sprintf("metadata=%v/extentBlocks=%d", meta, extentBlocks), func(t *testing.T) {
				root := udftest.Dir{ExtentBlocks: extentBlocks}
				for _, n := range files {
					root.Children = append(root.Children, udftest.File{Name: n, Data: []byte(n)})
				}
				im, lay := buildImage(t, udftest.Spec{Metadata: meta, Root: root})
				s := mustSpace(t, im, im.Size())
				e := rootEntry(t, s)
				crossing := 0
				for i := range files {
					off := rootFIDOffset(files, i)
					if off/sectorSize != (off+52-1)/sectorSize {
						crossing++
					}
				}
				if crossing == 0 || e.size <= 2*sectorSize {
					t.Fatalf("%d FIDs cross a block boundary in %d bytes", crossing, e.size)
				}
				if extentBlocks > 0 && len(lay.Entries["."].DataSectors) < 3 {
					t.Fatalf("directory data in %d extents", len(lay.Entries["."].DataSectors))
				}
				d := mustDir(t, s, e)
				if got := names(d); !slices.Equal(got, files) {
					t.Errorf("names %q", got)
				}
				for _, n := range files {
					c, ok := d.lookup(n)
					if !ok || c.icb.Location.Block != lay.Entries[n].Block || c.icb.Location.Partition != lay.Entries[n].Partition {
						t.Errorf("lookup(%s) = %+v, %v; entry at %+v", n, c.icb.Location, ok, lay.Entries[n])
					}
				}
			})
		}
	}
}

func TestReadDirectory_FIDsPerBlockLimit(t *testing.T) {
	root := udftest.Dir{FIDsPerBlockLimit: 3}
	files := manyNames(10)
	for _, n := range files {
		root.Children = append(root.Children, udftest.File{Name: n})
	}
	im, _ := buildImage(t, udftest.Spec{Metadata: true, Root: root})
	s := mustSpace(t, im, im.Size())
	if got := names(mustDir(t, s, rootEntry(t, s))); !slices.Equal(got, files) {
		t.Errorf("names %q", got)
	}
}

func TestReadDirectory_Embedded(t *testing.T) {
	for _, meta := range []bool{false, true} {
		t.Run(fmt.Sprintf("metadata=%v", meta), func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{Metadata: meta, Root: udftest.Dir{Children: []udftest.Node{
				udftest.Dir{Name: "e", Embedded: true, Children: []udftest.Node{
					udftest.File{Name: "x"}, udftest.Dir{Name: "y"},
				}},
			}}})
			s := mustSpace(t, im, im.Size())
			d, err := dirAt(t, s, lay, "e")
			if err != nil {
				t.Fatal(err)
			}
			if got := names(d); !slices.Equal(got, []string{"x", "y"}) {
				t.Errorf("names %q", got)
			}
			if y, _ := d.lookup("y"); !y.isDir {
				t.Error("y is not a directory")
			}
		})
	}
}

func TestReadDirectory_Deleted254And255Skipped(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "kept", Data: []byte("k")},
		udftest.File{Name: "d8", NameBytes: append([]byte{254}, "kept"...), Deleted: true},
		udftest.File{Name: "d16", NameBytes: []byte{255, 0, 'g', 0, 'o', 0, 'n', 0, 'e'}, Deleted: true},
		udftest.File{Name: "kept", NameID: 16, NameBytes: udftest.CS0("kept", 16), Deleted: true},
		udftest.File{Name: "empty", NameBytes: []byte{}, Deleted: true},
	}}})
	s := mustSpace(t, im, im.Size())
	d, err := dirAt(t, s, lay, ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := names(d); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("names %q, want [kept]", got)
	}
	for _, n := range []string{"gone", "\x00gone", ""} {
		if _, ok := d.lookup(n); ok {
			t.Errorf("lookup(%q) finds a deleted file", n)
		}
	}
}

func TestReadDirectory_LiveID254Rejected(t *testing.T) {
	for _, id := range []byte{254, 255, 9} {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
				udftest.File{Name: "x", NameBytes: []byte{id, 0, 'x'}},
			}}})
			s := mustSpace(t, im, im.Size())
			_, err := dirAt(t, s, lay, ".")
			if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.1.1" {
				t.Errorf("error %v, want UDF 2.50 2.1.1", err)
			}
		})
	}
}

func TestReadDirectory_HiddenListed(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "shown"},
		udftest.File{Name: "hidden", Hidden: true},
		udftest.Dir{Name: "hiddendir", Hidden: true},
	}}})
	s := mustSpace(t, im, im.Size())
	d, err := dirAt(t, s, lay, ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := names(d); !slices.Equal(got, []string{"shown", "hidden", "hiddendir"}) {
		t.Fatalf("names %q", got)
	}
	for i, want := range []bool{false, true, true} {
		if d.entries[i].hidden != want {
			t.Errorf("%s: hidden %v", d.entries[i].name, d.entries[i].hidden)
		}
	}
	if !d.entries[2].isDir || d.entries[1].isDir {
		t.Error("directory bits not recorded")
	}
}

func TestReadDirectory_ParentSkipped(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.Dir{Name: "sub", Children: []udftest.Node{udftest.File{Name: "f"}}},
	}}})
	s := mustSpace(t, im, im.Size())
	for _, path := range []string{".", "sub"} {
		d, err := dirAt(t, s, lay, path)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.entries) != 1 {
			t.Errorf("%s: names %q, want one", path, names(d))
		}
		for _, n := range []string{"", ".", ".."} {
			if _, ok := d.lookup(n); ok {
				t.Errorf("%s: lookup(%q) finds the parent", path, n)
			}
		}
	}
}

func TestReadDirectory_NonASCII(t *testing.T) {
	const clef = "\U0001D11E clef" // a surrogate pair in UTF-16
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "Gänsehirtin", NameID: 8},
		udftest.File{Name: "日本語", NameID: 16},
		udftest.Dir{Name: clef, NameID: 16},
	}}})
	if b := udftest.CS0(clef, 16); len(b) != 1+2*7 {
		t.Fatalf("%q encodes to %d bytes, want a surrogate pair", clef, len(b))
	}
	s := mustSpace(t, im, im.Size())
	d, err := dirAt(t, s, lay, ".")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Gänsehirtin", "日本語", clef}
	if got := names(d); !slices.Equal(got, want) {
		t.Fatalf("names %q, want %q", got, want)
	}
	for _, n := range want {
		if c, ok := d.lookup(n); !ok || c.translated {
			t.Errorf("lookup(%q) = %+v, %v", n, c, ok)
		}
	}
}

// nameCRC is the CRC of UDF 2.50 6.7.2 over the UTF-16 units of s, each
// high byte first, as 4 upper-case hex digits.
func nameCRC(units []uint16) string {
	b := make([]byte, 0, 2*len(units))
	for _, u := range units {
		b = append(b, byte(u>>8), byte(u))
	}
	return fmt.Sprintf("%04X", crc.Checksum(b))
}

func TestReadDirectory_Translated(t *testing.T) {
	slashName := "a_b#" + nameCRC(utf16.Encode([]rune("a/b.txt"))) + ".txt"
	loneName := "_x#" + nameCRC([]uint16{0xD800, 'x'})
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "a/b.txt", Data: []byte("slash")},
		udftest.File{Name: "lone", NameBytes: []byte{16, 0xD8, 0x00, 0, 'x'}, Data: []byte("lone")},
		udftest.File{Name: "plain", Data: []byte("plain")},
	}}})
	s := mustSpace(t, im, im.Size())
	d, err := dirAt(t, s, lay, ".")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{slashName, loneName, "plain"}
	if got := names(d); !slices.Equal(got, want) {
		t.Fatalf("names %q, want %q", got, want)
	}
	for i, tr := range []bool{true, true, false} {
		if d.entries[i].translated != tr {
			t.Errorf("%s: translated %v", d.entries[i].name, d.entries[i].translated)
		}
	}
	for _, c := range []struct{ lookup, entry string }{
		{"a/b.txt", "a/b.txt"},
		{slashName, "a/b.txt"},
		{"\uFFFDx", "\x10\xd8\x00\x00x"},
		{loneName, "\x10\xd8\x00\x00x"},
		{"plain", "plain"},
	} {
		got, ok := d.lookup(c.lookup)
		loc := lay.Entries[c.entry]
		if !ok || got.icb.Location.Block != loc.Block {
			t.Errorf("lookup(%q) = %+v, %v; want the entry at block %d", c.lookup, got.icb.Location, ok, loc.Block)
		}
	}
	if _, ok := d.lookup("a_b.txt"); ok {
		t.Error("lookup of a name not recorded nor generated succeeds")
	}
}

func TestReadDirectory_ListedNameWinsOverDecoded(t *testing.T) {
	// "\uFFFDx" is the decoded identifier of the file whose identifier has
	// an unpaired surrogate (decoded as U+FFFD) and the listed name of a
	// file recorded with U+FFFD itself; the listed name owns the key (UDF
	// 2.50 4.2.2.1).
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "lone", NameBytes: []byte{16, 0xD8, 0x00, 0, 'x'}},
		udftest.File{Name: "\uFFFDx", NameID: 16},
	}}})
	s := mustSpace(t, im, im.Size())
	d, err := dirAt(t, s, lay, ".")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := d.lookup("\uFFFDx")
	if want := lay.Entries["\uFFFDx"]; !ok || got.icb.Location.Block != want.Block || got.translated {
		t.Errorf("lookup = %+v, %v; want the entry at block %d", got, ok, want.Block)
	}
}

func TestReadDirectory_Duplicate(t *testing.T) {
	slashName := "a_b#" + nameCRC(utf16.Encode([]rune("a/b.txt"))) + ".txt"
	cases := map[string][]udftest.Node{
		"same name":     {udftest.File{Name: "x"}, udftest.File{Name: "y", NameBytes: []byte{8, 'x'}}},
		"8 and 16 bits": {udftest.File{Name: "x"}, udftest.File{Name: "y", NameBytes: udftest.CS0("x", 16)}},
		"file and dir":  {udftest.Dir{Name: "x"}, udftest.File{Name: "x"}},
	}
	for name, kids := range cases {
		t.Run(name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: kids}})
			s := mustSpace(t, im, im.Size())
			_, err := dirAt(t, s, lay, ".")
			if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.3.4.6" {
				t.Errorf("error %v, want UDF 2.50 2.3.4.6", err)
			}
		})
	}
	// A recorded name equal to the name generated for another identifier:
	// valid on the medium, not representable in one io/fs directory.
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: slashName}, udftest.File{Name: "a/b.txt"},
	}}})
	_, err := dirAt(t, mustSpace(t, im, im.Size()), lay, ".")
	if ue := wantUnsupported(t, err, "name collision after translation"); ue.Section != "UDF 2.50 4.2.2.1" {
		t.Errorf("Section %q", ue.Section)
	}
}

// growRoot appends extra to the directory data of the root of a builder
// volume without a metadata partition, whose data is one extent in one
// block: the Information Length and the extent length grow by len(extra)
// (ECMA-167 4/14.9.10, 4/14.14.1.1).
func growRoot(t *testing.T, im *udftest.Image, lay *udftest.Layout, extra []byte) {
	t.Helper()
	loc := lay.Entries["."]
	ent := im.Sector(loc.Sector)
	size := binary.LittleEndian.Uint64(ent[feInfoLen:])
	if int(size)+len(extra) > sectorSize || len(loc.DataSectors) != 1 {
		t.Fatalf("root data of %d bytes in %d extents", size, len(loc.DataSectors))
	}
	im.Patch(loc.DataSectors[0], int(size), extra)
	patchRetag(im, loc.Sector, feInfoLen, u64(size+uint64(len(extra))))
	patchRetag(im, loc.Sector, feAD, u32(uint32(size)+uint32(len(extra))))
}

func TestReadDirectory_ZerosInsideInfoLength(t *testing.T) {
	// A directory is FIDs only (ECMA-167 4/8.6 figure 4/5) up to its
	// Information Length (4/14.9.10): zeros there are no slack.
	for _, n := range []int{1, 4, 64, 1000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			im, lay, _ := smallDir(t, "a", "b")
			growRoot(t, im, lay, make([]byte, n))
			s := mustSpace(t, im, im.Size())
			_, err := s.readDirectory(rootEntry(t, s))
			if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/8.6" {
				t.Errorf("Section %q", ce.Section)
			}
		})
	}
}

func TestReadDirectory_Garbage(t *testing.T) {
	zerosThenByte := make([]byte, 64)
	zerosThenByte[40] = 1
	header := make([]byte, 40) // a FID tag cut short: 257, version 3, no checksum
	header[0], header[1], header[2] = 1, 1, 3
	cases := map[string][]byte{
		"zeros then a byte": zerosThenByte,
		"text":              []byte("garbage!"),
		"bad tag":           header,
		"short":             {1},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			im, lay, _ := smallDir(t, "a", "b")
			growRoot(t, im, lay, extra)
			s := mustSpace(t, im, im.Size())
			_, err := s.readDirectory(rootEntry(t, s))
			if ce := wantCorrupt(t, err); ce.Offset < 0 {
				t.Errorf("error %v has no offset", err)
			}
		})
	}
	t.Run("no FID", func(t *testing.T) {
		im, lay, _ := smallDir(t, "a")
		im.Patch(lay.Entries["."].DataSectors[0], 0, make([]byte, 40)) // the parent FID
		s := mustSpace(t, im, im.Size())
		_, err := s.readDirectory(rootEntry(t, s))
		wantCorrupt(t, err)
	})
}

// embeddedDir is a directory entry whose data, recorded in the entry
// (ECMA-167 4/14.6.8 form 3), is data.
func embeddedDir(data []byte) *entry {
	e := &entry{fileType: fileTypeDirectory, size: int64(len(data)), embedded: data}
	e.raw.ICB.Flags = desc.FormEmbedded
	return e
}

func TestReadDirectory_Limits(t *testing.T) {
	_, _, s := smallDir(t)
	t.Run("bytes", func(t *testing.T) {
		e := embeddedDir(nil)
		e.size = maxDirectoryData + 1
		_, err := s.readDirectory(e)
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("error %v, want limit", err)
		}
		// At the limit the data is read (and here fails as zeros).
		e = &entry{
			fileType: fileTypeDirectory, size: maxDirectoryData,
			ext: []extent{{off: 0, length: maxDirectoryData, pos: -1}},
		}
		_, err = s.readDirectory(e)
		if ce := wantCorrupt(t, err); ce.Reason == "limit" {
			t.Errorf("error %v at the limit", err)
		}
	})
	t.Run("entries", func(t *testing.T) {
		fid := func(chars uint8) []byte {
			f := make([]byte, 40)
			binary.LittleEndian.PutUint16(f[16:], 1)
			f[18] = chars
			udftest.Tag(udftest.TagFID, 3, 0, f, fidMin-16)
			return f
		}
		parent, deleted := fid(desc.FIDParent|desc.FIDDirectory), fid(desc.FIDDeleted)
		data := make([]byte, 0, 40*(maxDirectoryEntries+1))
		data = append(data, parent...)
		for range maxDirectoryEntries {
			data = append(data, deleted...)
		}
		if _, err := s.readDirectory(embeddedDir(data[:40*maxDirectoryEntries])); err != nil {
			t.Fatalf("%d FIDs: %v", maxDirectoryEntries, err)
		}
		_, err := s.readDirectory(embeddedDir(data))
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("error %v, want limit", err)
		}
	})
}

func TestReadDirectory_NotDirectory(t *testing.T) {
	_, lay, s := smallDir(t, "f")
	e := mustEntry(t, s, icbOf(lay))
	_, err := s.readDirectory(e)
	if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.6.6" {
		t.Errorf("Section %q", ce.Section)
	}
}

func TestReadDirectory_EmbeddedErrorOffset(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.Dir{Name: "e", Embedded: true, Children: []udftest.Node{udftest.File{Name: "x"}}},
	}}})
	n := lay.Entries["e"].Sector
	// Damage the identifier of the FID of x (after the 40-byte parent FID)
	// and keep the entry itself valid.
	im.Patch(n, feAD+40+fidMin+1, []byte{'y'})
	im.Retag(n, 0)
	s := mustSpace(t, im, im.Size())
	_, err := dirAt(t, s, lay, "e")
	if ce := wantCorrupt(t, err); ce.Offset != int64(n)*sectorSize {
		t.Errorf("Offset %d, want the ICB block at %d", ce.Offset, int64(n)*sectorSize)
	}
}

func TestReadDirectory_ImageEndBoundsData(t *testing.T) {
	// The reader holds the whole image, but the declared size ends before
	// the root directory data: the data is past the end of the image.
	im, lay, _ := smallDir(t, "a")
	end := lay.Entries["."].DataSectors[0]
	if lay.Entries["."].Sector >= end || uint64(lay.FSDBlock)+uint64(lay.PartitionStart) >= end {
		t.Fatalf("root data at sector %d precedes the descriptors", end)
	}
	s := mustSpace(t, im, int64(end)*sectorSize)
	_, err := s.readDirectory(rootEntry(t, s))
	wantCorrupt(t, err)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("error %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestReadDirectory_FSDIdentifierNotDecoded(t *testing.T) {
	im := openFixture(t, "bd250_winiso")
	s := mustSpace(t, im, im.Size)
	fs := s.vol.lvd.FileSet.Location
	blk, err := readFSD(s, fs.Partition, fs.Block)
	if err != nil {
		t.Fatal(err)
	}
	// File Set Identifier (ECMA-167 4/14.1.12): a 32-byte dstring whose
	// length byte exceeds the field (design 3.3 quirk 3).
	if l := blk[304+31]; l <= 31 {
		t.Fatalf("FSD identifier length byte %d: the fixture lost its quirk", l)
	}
	d := mustDir(t, s, rootEntry(t, s))
	if len(d.entries) == 0 {
		t.Error("empty root")
	}
}

func TestReadDirectory_ListedNameOwnsItsKey(t *testing.T) {
	// a's generated name "�_#XXXX" is also the decoded identifier of
	// b, whose unpaired surrogate decodes to U+FFFD. That decoded form is
	// not a name on the medium (UDF 2.50 4.2.2.1): the listed name of a
	// opens a, and b stays reachable by its own listed name.
	made := "�_#" + nameCRC([]uint16{0xFFFD, '/'})
	units := append([]uint16{0xD800}, utf16.Encode([]rune(made[len("�"):]))...)
	b := []byte{16}
	for _, u := range units {
		b = append(b, byte(u>>8), byte(u))
	}
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "a", NameBytes: []byte{16, 0xFF, 0xFD, 0, '/'}},
		udftest.File{Name: "b", NameBytes: b},
	}}})
	s := mustSpace(t, im, im.Size())
	d, err := dirAt(t, s, lay, ".")
	if err != nil {
		t.Fatal(err)
	}
	if d.entries[0].name != made {
		t.Fatalf("a is listed as %q, want %q", d.entries[0].name, made)
	}
	for _, c := range d.entries {
		got, ok := d.lookup(c.name)
		if !ok || got.icb != c.icb {
			t.Errorf("lookup of the listed name %q = %+v, %v; want %+v", c.name, got.icb.Location, ok, c.icb.Location)
		}
	}
	if got, _ := d.lookup(made); got.icb.Location.Block != lay.Entries[string([]byte{16, 0xFF, 0xFD, 0, '/'})].Block {
		t.Errorf("lookup(%q) does not open a", made)
	}
}

func TestReadDirectory_MirrorRecovers(t *testing.T) {
	for _, blk := range []uint32{0, 1} { // a block with the first FIDs, a block FIDs cross into
		t.Run(fmt.Sprintf("block %d", blk), func(t *testing.T) {
			im, lay, s, files := mirrorDir(t, true, 0)
			e := rootEntry(t, s)
			im.SetSector(lay.PartitionSector(1, e.ext[0].block+blk), nil)
			d, err := s.readDirectory(e)
			if err != nil {
				t.Fatalf("readDirectory: %v", err)
			}
			if got := names(d); !slices.Equal(got, files) {
				t.Errorf("names %q", got)
			}
		})
	}
	t.Run("block starting at a FID boundary", func(t *testing.T) {
		im, lay, s, files := mirrorDir(t, true, 10)
		e := rootEntry(t, s)
		if len(e.ext) != 1 || e.size < 3*sectorSize {
			t.Fatalf("directory of %d bytes in %d extents", e.size, len(e.ext))
		}
		// The last block: its FIDs start at its first byte, and a zeroed
		// copy must not pass for trailing slack.
		last := uint32((e.size - 1) / sectorSize)
		im.SetSector(lay.PartitionSector(1, e.ext[0].block+last), nil)
		d, err := s.readDirectory(e)
		if err != nil {
			t.Fatalf("readDirectory: %v", err)
		}
		if got := names(d); !slices.Equal(got, files) {
			t.Errorf("names %q", got)
		}
	})
	t.Run("main and mirror damaged in different blocks", func(t *testing.T) {
		// Block 0 is lost in the Metadata File, block 1 in the Mirror File:
		// together the copies hold every FID.
		im, lay, s, files := mirrorDir(t, true, 0)
		e := rootEntry(t, s)
		b := e.ext[0].block
		im.SetSector(lay.PartitionSector(1, b), nil)
		im.SetSector(mirrorSector(lay, b+1), nil)
		d, err := s.readDirectory(e)
		if err != nil {
			t.Fatalf("readDirectory: %v", err)
		}
		if got := names(d); !slices.Equal(got, files) {
			t.Errorf("names %q", got)
		}
	})
	t.Run("shared allocation", func(t *testing.T) {
		im, lay, s, _ := mirrorDir(t, false, 0)
		e := rootEntry(t, s)
		im.SetSector(lay.PartitionSector(1, e.ext[0].block+1), nil)
		_, err := s.readDirectory(e)
		wantCorrupt(t, err)
	})
	t.Run("both copies damaged", func(t *testing.T) {
		im, lay, s, _ := mirrorDir(t, true, 0)
		e := rootEntry(t, s)
		b := e.ext[0].block + 1
		im.SetSector(lay.PartitionSector(1, b), nil)
		im.SetSector(mirrorSector(lay, b), nil)
		_, err := s.readDirectory(e)
		if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.2.13" {
			t.Errorf("Section %q", ce.Section)
		}
	})
}
