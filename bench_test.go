package udf

import (
	"bytes"
	"io"
	"io/fs"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/gizzlepox/udf/internal/udftest"
)

// Benchmarks of design 11.6. Targets: sequential throughput within 10
// percent of the raw io.ReaderAt, zero allocations per ReadAt in steady
// state, warm Stat under 2 microseconds.

const (
	benchFileSize    = 1 << 30            // 1 GiB
	benchExtentBytes = benchFileSize / 64 // 64 extents of 16 MiB
	benchChunk       = 1 << 20            // 1 MiB reads
)

// benchTable is the repeating content of the benchmark file: byte off of
// the file is benchTable[off & 0xFFFF].
var benchTable = func() []byte {
	b := make([]byte, 1<<16)
	for i := range b {
		b[i] = byte(i*31 + i>>8)
	}
	return b
}()

// benchFill fills p with the bytes of the benchmark file from off.
func benchFill(off int64, p []byte) {
	for n := 0; n < len(p); {
		n += copy(p[n:], benchTable[(off+int64(n))&0xFFFF:])
	}
}

// patternReader is an image whose file data comes from benchFill at copy
// speed: a read inside one extent of the file is computed, any other read
// goes to the built image. It does not allocate for file data, so the
// benchmarks measure the package, not the test image.
type patternReader struct {
	im  *udftest.Image
	ext []patternExtent
}

// patternExtent is one extent of the file: length bytes at byte pos of
// the image hold the file from byte fileOff.
type patternExtent struct{ pos, length, fileOff int64 }

func (r *patternReader) ReadAt(p []byte, off int64) (int, error) {
	for _, x := range r.ext {
		if off >= x.pos && off+int64(len(p)) <= x.pos+x.length {
			benchFill(x.fileOff+off-x.pos, p)
			return len(p), nil
		}
	}
	return r.im.ReadAt(p, off)
}

// bigFileImage builds an image whose root holds big.bin, 1 GiB in 64
// extents, and returns its pattern reader.
func bigFileImage(tb testing.TB) *patternReader {
	tb.Helper()
	im, lay, err := udftest.Build(udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "big.bin", Size: benchFileSize, Fill: benchFill, ExtentBytes: benchExtentBytes},
	}}})
	if err != nil {
		tb.Fatalf("udftest.Build: %v", err)
	}
	r := &patternReader{im: im}
	for i, sec := range lay.Entries["big.bin"].DataSectors {
		r.ext = append(r.ext, patternExtent{
			pos: int64(sec) * sectorSize, length: benchExtentBytes, fileOff: int64(i) * benchExtentBytes,
		})
	}
	if len(r.ext) != 64 {
		tb.Fatalf("big.bin has %d extents, want 64", len(r.ext))
	}
	return r
}

// openBig opens big.bin of the image r.
func openBig(tb testing.TB, r *patternReader) *File {
	tb.Helper()
	fsys := mustOpen(tb, r, r.im.Size())
	f, err := fsys.OpenFile("big.bin")
	if err != nil {
		tb.Fatal(err)
	}
	return f
}

func BenchmarkReadSequential(b *testing.B) {
	r := bigFileImage(b)
	f := openBig(b, r)
	defer f.Close()
	buf := make([]byte, benchChunk)
	b.Run("udf", func(b *testing.B) {
		b.SetBytes(benchChunk)
		b.ReportAllocs()
		off := int64(0)
		for b.Loop() {
			if _, err := f.ReadAt(buf, off); err != nil {
				b.Fatal(err)
			}
			off = (off + benchChunk) % benchFileSize
		}
	})
	b.Run("direct", func(b *testing.B) {
		// The same bytes read straight from the reader at their image
		// offsets: the raw io.ReaderAt the target compares with.
		b.SetBytes(benchChunk)
		b.ReportAllocs()
		off := int64(0)
		for b.Loop() {
			x := r.ext[off/benchExtentBytes]
			if _, err := r.ReadAt(buf, x.pos+off-x.fileOff); err != nil {
				b.Fatal(err)
			}
			off = (off + benchChunk) % benchFileSize
		}
	})
}

func BenchmarkReadAtRandom(b *testing.B) {
	r := bigFileImage(b)
	f := openBig(b, r)
	defer f.Close()
	const size = 64 << 10
	buf := make([]byte, size)
	rng := rand.New(rand.NewPCG(1, 2))
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		off := rng.Int64N(benchFileSize/size) * size // aligned, so inside one extent
		if _, err := f.ReadAt(buf, off); err != nil {
			b.Fatal(err)
		}
	}
}

// deepDepth is the number of directories above the file of deepImage.
const deepDepth = 16

// deepImage builds an image with a file deepDepth directories down, each
// directory holding siblings, and returns the image as a bytes.Reader
// and the path of the file.
func deepImage(tb testing.TB) (*bytes.Reader, string) {
	tb.Helper()
	leaf := udftest.Dir{Children: []udftest.Node{udftest.File{Name: "file.txt", Data: []byte("deep")}}}
	elems := []string{"file.txt"}
	for i := deepDepth - 1; i >= 0; i-- {
		name := "d" + strconv.Itoa(i)
		leaf.Name = name
		kids := []udftest.Node{leaf}
		for j := range 8 {
			kids = append(kids, udftest.File{Name: name + "-f" + strconv.Itoa(j), Data: []byte("x")})
		}
		leaf = udftest.Dir{Children: kids}
		elems = append([]string{name}, elems...)
	}
	im, _, err := udftest.Build(udftest.Spec{Root: leaf})
	if err != nil {
		tb.Fatalf("udftest.Build: %v", err)
	}
	return bytes.NewReader(imageBytes(tb, im)), strings.Join(elems, "/")
}

// imageBytes returns the whole image im.
func imageBytes(tb testing.TB, im *udftest.Image) []byte {
	tb.Helper()
	b := make([]byte, im.Size())
	if _, err := im.ReadAt(b, 0); err != nil && err != io.EOF { //nolint:errorlint // ReadAt returns io.EOF itself
		tb.Fatal(err)
	}
	return b
}

func BenchmarkStatDeepCold(b *testing.B) {
	// Every Stat on a newly opened FS: nothing is cached but what Open
	// reads. Open itself is not timed.
	r, name := deepImage(b)
	b.ReportAllocs()
	for range b.N {
		b.StopTimer()
		fsys := mustOpen(b, r, r.Size())
		b.StartTimer()
		if _, err := fsys.Stat(name); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStatDeepWarm(b *testing.B) {
	r, name := deepImage(b)
	fsys := mustOpen(b, r, r.Size())
	if _, err := fsys.Stat(name); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := fsys.Stat(name); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReadDirLarge(b *testing.B) {
	// A directory of 100000 files, listed by FS.ReadDir on one FS.
	const n = 100000
	kids := make([]udftest.Node, n)
	for i := range kids {
		kids[i] = udftest.File{Name: "f" + strconv.Itoa(i)}
	}
	im, _, err := udftest.Build(udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.Dir{Name: "big", Children: kids},
	}}})
	if err != nil {
		b.Fatalf("udftest.Build: %v", err)
	}
	r := bytes.NewReader(imageBytes(b, im))
	fsys := mustOpen(b, r, r.Size())
	b.ReportAllocs()
	for b.Loop() {
		ents, err := fs.ReadDir(fsys, "big")
		if err != nil || len(ents) != n {
			b.Fatalf("ReadDir: %d entries, %v", len(ents), err)
		}
	}
}

func BenchmarkStatWarmFixture(b *testing.B) {
	// A stream of a real disc layout: three elements.
	fsys, _ := openFixtureFS(b, "bd250_imgburn")
	const name = "BDMV/STREAM/00007.m2ts"
	if _, err := fsys.Stat(name); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := fsys.Stat(name); err != nil {
			b.Fatal(err)
		}
	}
}
