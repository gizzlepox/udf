package udf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/udftest"
)

// mustOpenFile is FS.OpenFile that fails the test on an error.
func mustOpenFile(t *testing.T, fsys *FS, name string) *File {
	t.Helper()
	f, err := fsys.OpenFile(name)
	if err != nil {
		t.Fatalf("OpenFile(%q): %v", name, err)
	}
	return f
}

// patternBytes returns n bytes of pattern from offset 0.
func patternBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = pattern(int64(i))
	}
	return b
}

func TestFile_ReadDirPaging(t *testing.T) {
	fsys, _, _ := rootOf(t, udftest.Dir{Name: "d", Children: []udftest.Node{
		udftest.File{Name: "1"},
		udftest.File{Name: "2"},
		udftest.Dir{Name: "3"},
		udftest.File{Name: "4"},
		udftest.File{Name: "5"},
	}})
	d := mustOpenFile(t, fsys, "d")
	defer d.Close()
	var got []string
	for _, want := range []int{2, 2, 1} {
		ents, err := d.ReadDir(2)
		if len(ents) != want || err != nil {
			t.Fatalf("ReadDir(2) = %d entries, %v; want %d, nil", len(ents), err, want)
		}
		for _, e := range ents {
			got = append(got, e.Name())
		}
	}
	if s := strings.Join(got, ""); s != "12345" {
		t.Errorf("entries %q, want FID order", got)
	}
	if ents, err := d.ReadDir(2); len(ents) != 0 || err != io.EOF { //nolint:errorlint // the fs.ReadDirFile contract: io.EOF itself
		t.Errorf("ReadDir(2) at the end = %d, %v; want 0, io.EOF", len(ents), err)
	}
	if ents, err := d.ReadDir(-1); len(ents) != 0 || err != nil {
		t.Errorf("ReadDir(-1) at the end = %d, %v; want 0, nil", len(ents), err)
	}
	d2 := mustOpenFile(t, fsys, "d")
	defer d2.Close()
	if ents, err := d2.ReadDir(0); len(ents) != 5 || err != nil {
		t.Errorf("ReadDir(0) = %d, %v; want all 5", len(ents), err)
	}
	f := mustOpenFile(t, fsys, "d/1")
	defer f.Close()
	_, err := f.ReadDir(1)
	wantPathError(t, err, "readdir", "d/1", fs.ErrInvalid)
}

func TestFile_SeekAndRead(t *testing.T) {
	const size = 3*sectorSize + 123
	want := patternBytes(size)
	fsys, _, _ := rootOf(t, udftest.File{Name: "f", Size: size, Pattern: pattern, ExtentBytes: sectorSize})
	f := mustOpenFile(t, fsys, "f")
	defer f.Close()
	if err := iotest.TestReader(f, want); err != nil {
		t.Fatal(err)
	}
	seek := func(off int64, whence int, wantPos int64) {
		t.Helper()
		if pos, err := f.Seek(off, whence); pos != wantPos || err != nil {
			t.Fatalf("Seek(%d, %d) = %d, %v; want %d", off, whence, pos, err, wantPos)
		}
	}
	read := func(n int, wantOff int) {
		t.Helper()
		p := make([]byte, n)
		got, err := io.ReadFull(f, p)
		if got != n || err != nil || !bytes.Equal(p, want[wantOff:wantOff+n]) {
			t.Fatalf("read %d at %d = %d, %v", n, wantOff, got, err)
		}
	}
	seek(2047, io.SeekStart, 2047)
	read(10, 2047)
	seek(5, io.SeekCurrent, 2062)
	read(3000, 2062)
	seek(-23, io.SeekEnd, size-23)
	read(23, size-23)
	if n, err := f.Read(make([]byte, 1)); n != 0 || err != io.EOF { //nolint:errorlint // the io.Reader contract: io.EOF itself
		t.Errorf("Read at the end = %d, %v", n, err)
	}
	seek(size+100, io.SeekStart, size+100)
	if n, err := f.Read(make([]byte, 1)); n != 0 || err != io.EOF { //nolint:errorlint // the io.Reader contract: io.EOF itself
		t.Errorf("Read past the end = %d, %v", n, err)
	}
	for _, c := range []struct {
		off    int64
		whence int
	}{{-1, io.SeekStart}, {-size - 101, io.SeekCurrent}, {-size - 1, io.SeekEnd}, {0, 3}, {0, -1}} {
		_, err := f.Seek(c.off, c.whence)
		wantPathError(t, err, "seek", "f", fs.ErrInvalid)
	}
	if pos, _ := f.Seek(0, io.SeekCurrent); pos != size+100 {
		t.Errorf("a failed Seek moved the offset to %d", pos)
	}
	_, err := f.ReadAt(make([]byte, 1), -1)
	wantPathError(t, err, "read", "f", fs.ErrInvalid)

	d := mustOpenFile(t, fsys, ".")
	defer d.Close()
	_, err = d.Read(make([]byte, 1))
	wantPathError(t, err, "read", ".", fs.ErrInvalid)
	_, err = d.ReadAt(make([]byte, 1), 0)
	wantPathError(t, err, "read", ".", fs.ErrInvalid)
	_, err = d.Seek(0, io.SeekStart)
	wantPathError(t, err, "seek", ".", fs.ErrInvalid)
}

func TestFile_Closed(t *testing.T) {
	fsys, _, _ := rootOf(t, udftest.File{Name: "f", Data: []byte("data")})
	for _, name := range []string{"f", "."} {
		f := mustOpenFile(t, fsys, name)
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := f.Read(make([]byte, 1))
		wantPathError(t, err, "read", name, fs.ErrClosed)
		_, err = f.ReadAt(make([]byte, 1), 0)
		wantPathError(t, err, "read", name, fs.ErrClosed)
		_, err = f.Seek(0, io.SeekStart)
		wantPathError(t, err, "seek", name, fs.ErrClosed)
		_, err = f.Stat()
		wantPathError(t, err, "stat", name, fs.ErrClosed)
		_, err = f.ReadDir(-1)
		wantPathError(t, err, "readdir", name, fs.ErrClosed)
		_, err = f.WriteTo(io.Discard)
		wantPathError(t, err, "read", name, fs.ErrClosed)
		wantPathError(t, f.Close(), "close", name, fs.ErrClosed)
	}
}

func TestFile_ReadAtConcurrent(t *testing.T) {
	const fixture = "bd250_imgburn"
	fsys, _ := openFixtureFS(t, fixture)
	var path, want string
	for _, e := range expectedListing(t, fixture).Entries {
		if e.Size == survey[fixture].largest {
			path, want = e.Path, e.WindowsSHA256
		}
	}
	if path == "" {
		t.Fatal("the largest file of the survey is not listed")
	}
	f := mustOpenFile(t, fsys, path)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	// The windows in 1 MiB pieces, spread over 8 goroutines that share f.
	type piece struct{ off, at, n int64 }
	var pieces []piece
	var total int64
	for _, w := range skel.Windows(fi.Size()) {
		for off := w.Off; off < w.Off+w.Len; off += 1 << 20 {
			n := min(1<<20, w.Off+w.Len-off)
			pieces = append(pieces, piece{off, total, n})
			total += n
		}
	}
	buf := make([]byte, total)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for g := range 8 {
		wg.Go(func() {
			for i := g; i < len(pieces); i += 8 {
				p := pieces[i]
				n, err := f.ReadAt(buf[p.at:p.at+p.n], p.off)
				if int64(n) != p.n || err != nil && !errors.Is(err, io.EOF) {
					errs[g] = err
					if err == nil {
						errs[g] = io.ErrShortBuffer
					}
					return
				}
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf)
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Errorf("window SHA-256 %s, want %s", got, want)
	}
}

func TestFile_WriteTo(t *testing.T) {
	const size = 5*sectorSize + 7
	want := patternBytes(size)
	fsys, _, _ := rootOf(
		t,
		udftest.File{Name: "f", Size: size, Pattern: pattern, ExtentBytes: 2 * sectorSize},
		udftest.File{Name: "empty"},
	)
	f := mustOpenFile(t, fsys, "f")
	defer f.Close()
	var _ io.WriterTo = f
	var b bytes.Buffer
	if n, err := f.WriteTo(&b); n != size || err != nil || !bytes.Equal(b.Bytes(), want) {
		t.Fatalf("WriteTo = %d, %v", n, err)
	}
	if n, err := f.WriteTo(&b); n != 0 || err != nil {
		t.Errorf("WriteTo at the end = %d, %v", n, err)
	}
	if _, err := f.Seek(100, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	if n, err := io.Copy(&b, f); n != size-110 || err != nil || !bytes.Equal(b.Bytes(), want[110:]) {
		t.Errorf("io.Copy after a Read = %d, %v", n, err)
	}
	e := mustOpenFile(t, fsys, "empty")
	defer e.Close()
	if n, err := e.WriteTo(&b); n != 0 || err != nil {
		t.Errorf("WriteTo of an empty file = %d, %v", n, err)
	}
	d := mustOpenFile(t, fsys, ".")
	defer d.Close()
	_, err := d.WriteTo(&b)
	wantPathError(t, err, "read", ".", fs.ErrInvalid)

	// A writer error stops the copy and is returned as is.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	werr := errors.New("full")
	if _, err := f.WriteTo(failWriter{werr}); !errors.Is(err, werr) {
		t.Errorf("WriteTo into a failing writer: %v", err)
	}
}

// failWriter fails every write with err.
type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

func TestFile_StatNames(t *testing.T) {
	fsys, _, _ := rootOf(t, udftest.Dir{Name: "d", Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("abc")}}})
	for name, want := range map[string]string{".": ".", "d": "d", "d/f": "f"} {
		f := mustOpenFile(t, fsys, name)
		fi, err := f.Stat()
		f.Close()
		if err != nil || fi.Name() != want {
			t.Errorf("Stat of %q: name %q, %v", name, fi.Name(), err)
		}
	}
	var _ fs.ReadDirFile = mustOpenFile(t, fsys, "d")
	var _ interface {
		fs.ReadDirFS
		fs.StatFS
		fs.ReadFileFS
		fs.ReadLinkFS
	} = fsys
}
