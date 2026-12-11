package udf

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/skelgen"
)

// Real images (design 11.5). TestRealImages runs only with UDF_REAL_IMAGES
// naming a directory and 7-Zip installed. Environment:
//
//	UDF_REAL_IMAGES     directory searched recursively for *.iso (any case)
//	UDF_7Z              7-Zip executable (default 7z)
//	UDF_REAL_FULL=1     whole-file hashes, and the skeleton route for every image
//	UDF_REAL_FULL_FILES regular expression over "<image file name>/<path>":
//	                    matching files are hashed whole
//	UDF_REAL_MOUNTS     file of "<image path>\t<directory>" lines: a read-only
//	                    kernel mount of the image, used as a further oracle
//	UDF_REAL_PARALLEL=1 run the images in parallel (bounded by -test.parallel)
//
// Files up to realWholeLimit are hashed whole; larger files over their
// first and last realWindow bytes, the library reading only those ranges
// with ReadAt.
const (
	realWholeLimit = 1 << 30
	realWindow     = 64 << 20
	realChunk      = 4 << 20
)

type realConfig struct {
	sevenZip  string
	full      bool
	fullFiles *regexp.Regexp
	mounts    map[string]string
}

// ranges returns the byte ranges of a file of the given size that are
// compared.
func (c *realConfig) ranges(image, name string, size int64) []skel.Range {
	if c.full || size <= realWholeLimit ||
		c.fullFiles != nil && c.fullFiles.MatchString(filepath.Base(image)+"/"+name) {
		return []skel.Range{{Off: 0, Len: size}}
	}
	return []skel.Range{{Off: 0, Len: realWindow}, {Off: size - realWindow, Len: realWindow}}
}

func isWhole(rs []skel.Range, size int64) bool {
	return len(rs) == 1 && rs[0].Off == 0 && rs[0].Len == size
}

func TestRealImages(t *testing.T) {
	root := os.Getenv("UDF_REAL_IMAGES")
	if root == "" {
		t.Skip("UDF_REAL_IMAGES not set")
	}
	cfg := &realConfig{sevenZip: cmp.Or(os.Getenv("UDF_7Z"), "7z"), full: os.Getenv("UDF_REAL_FULL") == "1"}
	if _, err := exec.LookPath(cfg.sevenZip); err != nil {
		t.Skipf("7-Zip not found: %v", err)
	}
	if v := os.Getenv("UDF_REAL_FULL_FILES"); v != "" {
		cfg.fullFiles = regexp.MustCompile(v)
	}
	cfg.mounts = readMounts(t, os.Getenv("UDF_REAL_MOUNTS"))
	parallel := os.Getenv("UDF_REAL_PARALLEL") == "1"
	var images []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.EqualFold(filepath.Ext(p), ".iso") {
			images = append(images, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) == 0 {
		t.Fatalf("no *.iso below %s", root)
	}
	slices.Sort(images)
	for _, p := range images {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			rel = p
		}
		// One level of subtests: -run matches each path separator as a
		// subtest boundary.
		t.Run(strings.ReplaceAll(filepath.ToSlash(rel), "/", "|"), func(t *testing.T) {
			if parallel {
				t.Parallel()
			}
			checkRealImage(t, cfg, p)
		})
	}
}

func readMounts(t *testing.T, path string) map[string]string {
	t.Helper()
	m := map[string]string{}
	if path == "" {
		return m
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		img, dir, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("UDF_REAL_MOUNTS: bad line %q", line)
		}
		m[img] = dir
	}
	return m
}

// realEntry is one listed item, in the form of the 7-Zip listing.
type realEntry = skelgen.Entry

// listFS lists every path below the root of fsys with its directory flag
// and size, sorted by path.
func listFS(fsys fs.FS) ([]realEntry, error) {
	var out []realEntry
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		e := realEntry{Path: p, Dir: d.IsDir()}
		if !e.Dir {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			e.Size = fi.Size()
		}
		out = append(out, e)
		return nil
	})
	sortEntries(out)
	return out, err
}

func sortEntries(es []realEntry) {
	slices.SortFunc(es, func(a, b realEntry) int { return strings.Compare(a.Path, b.Path) })
}

// sameListing reports the first difference in paths, directory flags and
// sizes between two listings sorted by path.
func sameListing(got, want []realEntry) error {
	for i := range max(len(got), len(want)) {
		switch {
		case i >= len(got):
			return fmt.Errorf("missing %s (and %d more)", want[i].Path, len(want)-i-1)
		case i >= len(want):
			return fmt.Errorf("extra %s (and %d more)", got[i].Path, len(got)-i-1)
		}
		g, w := got[i], want[i]
		if g.Path != w.Path || g.Dir != w.Dir || g.Size != w.Size {
			return fmt.Errorf("entry %d: %s dir %v size %d, want %s dir %v size %d",
				i, g.Path, g.Dir, g.Size, w.Path, w.Dir, w.Size)
		}
	}
	return nil
}

// hashRanges hashes the ranges of r (ReadAt only) and returns the bytes
// read before an error.
func hashRanges(r io.ReaderAt, rs []skel.Range) (string, int64, error) {
	h := sha256.New()
	buf := make([]byte, realChunk)
	var done int64
	for _, rg := range rs {
		for off := rg.Off; off < rg.Off+rg.Len; {
			p := buf[:min(int64(len(buf)), rg.Off+rg.Len-off)]
			n, err := r.ReadAt(p, off)
			h.Write(p[:n])
			done += int64(n)
			off += int64(n)
			if n == len(p) {
				continue
			}
			if err == nil {
				err = io.ErrNoProgress
			}
			return "", done, err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), done, nil
}

// realTime reports whether name is a real-time file (file type 249, UDF
// 2.50 2.3.5.2.1). Reading its data is out of scope (design 1 and 6.6), so
// for such a file the test checks only that a read fails with an
// *UnsupportedError.
func realTime(t *testing.T, fsys *FS, name string) bool {
	t.Helper()
	fi, err := fsys.Lstat(name)
	if err != nil || fi.Mode()&fs.ModeIrregular == 0 {
		return false
	}
	f, err := fsys.OpenFile(name)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return true
	}
	defer f.Close()
	var ue *UnsupportedError
	if _, err := f.ReadAt(make([]byte, 1), 0); !errors.As(err, &ue) {
		t.Errorf("%s: reading a real-time file gave %v, want an *UnsupportedError", name, err)
	}
	return true
}

// libHash hashes the given ranges of a file of fsys.
func libHash(fsys *FS, name string, rs []skel.Range) (string, error) {
	f, err := fsys.OpenFile(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, _, err := hashRanges(f, rs)
	return h, err
}

// sevenZipHashes streams every file of the image through `7z x -so`, which
// writes them in listing order, and hashes the ranges of each file. hashed
// is called with each result as soon as it is known.
func sevenZipHashes(ctx context.Context, cfg *realConfig, image string, entries []realEntry,
	hashed func(i int, h string),
) error {
	args := []string{"x", "-so", "-tudf", "-bd", image}
	cmd := exec.CommandContext(ctx, cfg.sevenZip, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		return err
	}
	br := bufio.NewReaderSize(stdout, realChunk)
	var herr error
	for i, e := range entries {
		if e.Dir {
			continue
		}
		h := sha256.New()
		var pos int64
		for _, rg := range cfg.ranges(image, e.Path, e.Size) {
			if _, herr = io.CopyN(io.Discard, br, rg.Off-pos); herr != nil {
				break
			}
			if _, herr = io.CopyN(h, br, rg.Len); herr != nil {
				break
			}
			pos = rg.Off + rg.Len
		}
		if herr == nil {
			_, herr = io.CopyN(io.Discard, br, e.Size-pos)
		}
		if herr != nil {
			herr = fmt.Errorf("7z stream at %s: %w", e.Path, herr)
			break
		}
		hashed(i, hex.EncodeToString(h.Sum(nil)))
	}
	if herr == nil {
		if n, _ := io.Copy(io.Discard, br); n != 0 {
			herr = fmt.Errorf("7z streamed %d bytes beyond the listed files", n)
		}
	} else {
		_, _ = io.Copy(io.Discard, br)
	}
	if werr := cmd.Wait(); werr != nil {
		return fmt.Errorf("7z %s: %w\n%s", strings.Join(args, " "), werr, errOut.String())
	}
	return herr
}

// realStats are the counts logged for an image and checked against the
// LVID and the survey.
type realStats struct {
	files, dirs uint32 // dirs include the root
	largest     int64
	largestPath string
	over1GiB    int
}

func countEntries(es []realEntry) realStats {
	s := realStats{dirs: 1}
	for _, e := range es {
		if e.Dir {
			s.dirs++
			continue
		}
		s.files++
		if e.Size > s.largest {
			s.largest, s.largestPath = e.Size, e.Path
		}
		if e.Size > 1<<30 {
			s.over1GiB++
		}
	}
	return s
}

func checkRealImage(t *testing.T, cfg *realConfig, image string) {
	start := time.Now()
	f, err := os.Open(image)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	size := fi.Size()
	fsys, err := Open(f, size)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	info := fsys.VolumeInfo()
	lib, err := listFS(fsys)
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	st := countEntries(lib)
	t.Logf("volume %q (LVD %q, impl %q), revision %x, %d bytes, %d files, %d dirs, largest %s %d, %d over 1 GiB, truncated %v",
		info.VolumeID, info.LogicalVolumeID, info.ImplementationID, info.Revision, size,
		st.files, st.dirs, st.largestPath, st.largest, st.over1GiB, fsys.vol.truncated)
	checkRealCounts(t, fsys, size, st)

	var oracles []string
	ctx := context.Background()
	want, zerr := skelgen.SevenZipList(ctx, cfg.sevenZip, image)
	if zerr == nil {
		order := slices.Clone(want)
		sortEntries(want)
		if err := sameListing(lib, want); err != nil {
			t.Errorf("listing against 7-Zip: %v", err)
		} else {
			compareSevenZip(t, cfg, fsys, image, order)
			oracles = append(oracles, "7z")
		}
	} else {
		t.Logf("7-Zip refuses the image: %s", firstLines(zerr.Error(), 12))
	}
	if fsys.vol.truncated {
		if compareSibling(t, cfg, fsys, image, lib) {
			oracles = append(oracles, "extracted tree")
		}
	} else if zerr != nil || cfg.full {
		if skeletonRoute(t, cfg, f, size, lib) {
			oracles = append(oracles, "skeleton+7z")
		}
	}
	if dir, ok := cfg.mounts[image]; ok {
		compareTree(t, cfg, fsys, image, lib, dir, false)
		oracles = append(oracles, "kernel mount")
	}
	if len(oracles) == 0 {
		t.Error("no oracle confirmed the image")
	}
	t.Logf("oracles %s; %s", strings.Join(oracles, ", "), time.Since(start).Round(time.Second))
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	var keep []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
	}
	if len(keep) > n {
		keep = append(keep[:n], "...")
	}
	return strings.Join(keep, " | ")
}

// checkRealCounts compares the counts of the walk with the LVID (UDF 2.50
// 2.2.6.4) and, for the discs the fixtures were cut from, with the survey.
func checkRealCounts(t *testing.T, fsys *FS, size int64, st realStats) {
	t.Helper()
	if l := fsys.vol.lvid; l != nil && l.Impl != nil {
		if l.Impl.Files != st.files || l.Impl.Dirs != st.dirs {
			t.Errorf("walk found %d files, %d dirs; LVID records %d, %d", st.files, st.dirs, l.Impl.Files, l.Impl.Dirs)
		}
	} else {
		t.Log("no LVID Implementation Use counts")
	}
	for name, sv := range survey {
		if sv.bytes != size || sv.volumeID != fsys.VolumeID() {
			continue
		}
		if sv.files != st.files || sv.dirs != st.dirs || sv.largest != st.largest || sv.over1GiB != st.over1GiB ||
			sv.revision != fsys.Revision() {
			t.Errorf("survey %s (row %d): files %d dirs %d largest %d over %d rev %x; walk %d %d %d %d rev %x",
				name, sv.row, sv.files, sv.dirs, sv.largest, sv.over1GiB, sv.revision,
				st.files, st.dirs, st.largest, st.over1GiB, fsys.Revision())
		}
		t.Logf("matches survey row %d (fixture %s)", sv.row, name)
	}
}

// compareSevenZip hashes every file with 7-Zip and with the library. Both
// run at once in listing order, so the library mostly reads what 7-Zip has
// just brought into the page cache.
//
// order is the 7-Zip listing in its own order, the order of `7z x -so`.
func compareSevenZip(t *testing.T, cfg *realConfig, fsys *FS, image string, order []realEntry) {
	t.Helper()
	want := make([]string, len(order))
	ready := make([]chan struct{}, len(order))
	for i := range ready {
		ready[i] = make(chan struct{})
	}
	zerr := make(chan error, 1)
	go func() {
		err := sevenZipHashes(context.Background(), cfg, image, order, func(i int, h string) {
			want[i] = h
			close(ready[i])
		})
		for i := range ready {
			select {
			case <-ready[i]:
			default:
				close(ready[i])
			}
		}
		zerr <- err
	}()
	var whole, windowed, rt int
	for i, e := range order {
		if e.Dir {
			continue
		}
		if realTime(t, fsys, e.Path) {
			<-ready[i]
			rt++
			continue
		}
		rs := cfg.ranges(image, e.Path, e.Size)
		got, err := libHash(fsys, e.Path, rs)
		<-ready[i]
		switch {
		case err != nil:
			t.Errorf("%s: %v", e.Path, err)
		case want[i] == "":
		case got != want[i]:
			t.Errorf("%s: SHA-256 %s, 7-Zip %s", e.Path, got, want[i])
		case isWhole(rs, e.Size):
			whole++
		default:
			windowed++
		}
	}
	if err := <-zerr; err != nil {
		t.Errorf("7-Zip hashes: %v", err)
	}
	t.Logf("7-Zip: listing equal (%d entries), %d files equal whole, %d equal over first and last %d MiB, %d real-time files not read",
		len(order), whole, windowed, realWindow>>20, rt)
}

// skeletonRoute builds a skeleton of the image, requires the library's
// listing of it to equal the listing of the real image and, when 7-Zip
// lists the skeleton, the mapping proof: the library's listing and stamped
// hashes on the skeleton equal 7-Zip's (design 11.5 step 3). It reports
// whether the mapping proof ran.
func skeletonRoute(t *testing.T, cfg *realConfig, r io.ReaderAt, size int64, lib []realEntry) bool {
	t.Helper()
	start := time.Now()
	sk, sst, err := skelgen.Build(r, size, skelgen.Options{})
	if err != nil {
		t.Errorf("skeleton: %v", err)
		return false
	}
	skFS, err := Open(sk, sk.Size)
	if err != nil {
		t.Errorf("skeleton: Open: %v", err)
		return false
	}
	skList, err := listFS(skFS)
	if err != nil {
		t.Errorf("skeleton: walk: %v", err)
		return false
	}
	if err := sameListing(skList, lib); err != nil {
		t.Errorf("skeleton listing against the real image: %v", err)
		return false
	}
	t.Logf("skeleton: %d stored, %d stamped sectors; listing equals the real image (%s)",
		sst.Stored, sst.Stamped, time.Since(start).Round(time.Second))
	ctx := context.Background()
	if _, err := skelgen.Probe(ctx, sk, cfg.sevenZip, t.TempDir()); err != nil {
		t.Logf("skeleton: 7-Zip refuses it too, no mapping proof: %s", firstLines(err.Error(), 6))
		return false
	}
	l, err := skelgen.Oracle(ctx, sk, cfg.sevenZip, t.TempDir())
	if err != nil {
		t.Errorf("skeleton oracle: %v", err)
		return false
	}
	want := slices.Clone(l.Entries)
	sortEntries(want)
	if err := sameListing(skList, want); err != nil {
		t.Errorf("skeleton listing against 7-Zip: %v", err)
		return false
	}
	rt := 0
	for _, w := range want {
		if w.Dir {
			continue
		}
		if realTime(t, skFS, w.Path) {
			rt++
			continue
		}
		rs, h := skel.Windows(w.Size), w.WindowsSHA256
		if cfg.full || w.Size <= realWholeLimit {
			rs, h = []skel.Range{{Off: 0, Len: w.Size}}, w.SHA256
		}
		got, err := libHash(skFS, w.Path, rs)
		switch {
		case err != nil:
			t.Errorf("skeleton %s: %v", w.Path, err)
		case got != h:
			t.Errorf("skeleton %s: SHA-256 %s, 7-Zip %s", w.Path, got, h)
		}
	}
	t.Logf("skeleton: mapping proof against 7-Zip (normalized %v, status %s, %d real-time files not read) (%s)",
		l.Normalized, l.SevenZipStatus, rt, time.Since(start).Round(time.Second))
	return true
}

// listTree lists the directory tree at dir, or the top-level names of tops
// below dir when tops is non-nil, in the form of listFS.
func listTree(dir string, tops []string) ([]realEntry, error) {
	var out []realEntry
	walk := func(base string) error {
		return filepath.WalkDir(filepath.Join(dir, base), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil || rel == "." {
				return err
			}
			e := realEntry{Path: filepath.ToSlash(rel), Dir: d.IsDir()}
			if !e.Dir {
				fi, err := d.Info()
				if err != nil {
					return err
				}
				e.Size = fi.Size()
			}
			out = append(out, e)
			return nil
		})
	}
	if tops == nil {
		tops = []string{"."}
	}
	for _, top := range tops {
		if err := walk(top); err != nil {
			return nil, err
		}
	}
	sortEntries(out)
	return out, nil
}

// compareTree compares the library's listing and file contents with a
// directory tree: a kernel mount of the image, or (truncated) the tree
// extracted beside a truncated image. For a truncated image a read may fail
// past the end of the image, but only with an error wrapping
// io.ErrUnexpectedEOF, and the bytes read before must match.
func compareTree(t *testing.T, cfg *realConfig, fsys *FS, image string, lib []realEntry, dir string, truncated bool) bool {
	t.Helper()
	var tops []string
	if truncated {
		for _, e := range lib {
			if e.Dir && !strings.Contains(e.Path, "/") {
				tops = append(tops, e.Path)
			}
		}
	}
	want, err := listTree(dir, tops)
	if err != nil {
		t.Errorf("tree %s: %v", dir, err)
		return false
	}
	if err := sameListing(lib, want); err != nil {
		t.Errorf("listing against %s: %v", dir, err)
		return false
	}
	var whole, windowed, short, rt int
	for _, e := range lib {
		if e.Dir {
			continue
		}
		if realTime(t, fsys, e.Path) {
			rt++
			continue
		}
		rs := cfg.ranges(image, e.Path, e.Size)
		ok, cut := compareFile(t, fsys, e.Path, filepath.Join(dir, filepath.FromSlash(e.Path)), rs, truncated)
		switch {
		case !ok:
		case cut:
			short++
		case isWhole(rs, e.Size):
			whole++
		default:
			windowed++
		}
	}
	t.Logf("tree %s: listing equal (%d entries), %d files equal whole, %d equal over first and last %d MiB, %d end past the image end (equal up to there), %d real-time files not read",
		dir, len(lib), whole, windowed, realWindow>>20, short, rt)
	return true
}

// compareFile compares the ranges of name in fsys with the file at path,
// chunk by chunk. cut reports a read that failed past the end of a
// truncated image after the bytes before it matched.
func compareFile(t *testing.T, fsys *FS, name, path string, rs []skel.Range, truncated bool) (ok, cut bool) {
	t.Helper()
	lf, err := fsys.OpenFile(name)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return false, false
	}
	defer lf.Close()
	of, err := os.Open(path)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return false, false
	}
	defer of.Close()
	a, b := make([]byte, realChunk), make([]byte, realChunk)
	for _, rg := range rs {
		for off := rg.Off; off < rg.Off+rg.Len; {
			n := min(int64(realChunk), rg.Off+rg.Len-off)
			if _, err := of.ReadAt(b[:n], off); err != nil {
				t.Errorf("%s: oracle read at %d: %v", name, off, err)
				return false, false
			}
			got, err := lf.ReadAt(a[:n], off)
			if !bytes.Equal(a[:got], b[:got]) {
				t.Errorf("%s: content differs in [%d, %d)", name, off, off+int64(got))
				return false, false
			}
			if int64(got) != n {
				if truncated && errors.Is(err, io.ErrUnexpectedEOF) && errors.Is(err, ErrCorrupt) {
					return true, true
				}
				t.Errorf("%s: ReadAt(%d) = %d, %v", name, off, got, err)
				return false, false
			}
			off += n
		}
	}
	return true, false
}

// compareSibling checks a truncated image against the tree extracted beside
// it (design 3.2: the BDMV and CERTIFICATE folders next to the image).
func compareSibling(t *testing.T, cfg *realConfig, fsys *FS, image string, lib []realEntry) bool {
	t.Helper()
	dir := filepath.Dir(image)
	for _, e := range lib {
		if e.Dir && !strings.Contains(e.Path, "/") {
			if _, err := os.Stat(filepath.Join(dir, e.Path)); err != nil {
				t.Errorf("truncated image without the extracted tree beside it: %v", err)
				return false
			}
		}
	}
	return compareTree(t, cfg, fsys, image, lib, dir, true)
}
