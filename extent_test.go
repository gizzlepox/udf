package udf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/udftest"
)

func TestReadAt_FixtureWindows(t *testing.T) {
	for _, tc := range []struct{ fixture, path string }{
		{"dvd102_apple", "VIDEO_TS/VTS_01_1.VOB"},
		{"bd250_imgburn", "BDMV/STREAM/00007.m2ts"},
		{"bd250_winiso", "BDMV/STREAM/00005.m2ts"},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			im := openFixture(t, tc.fixture)
			s := mustSpace(t, im, im.Size)
			var want string
			for _, en := range expectedListing(t, tc.fixture).Entries {
				if en.Path == tc.path {
					want = en.WindowsSHA256
				}
			}
			if want == "" {
				t.Fatalf("%s not listed", tc.path)
			}
			e := mustEntry(t, s, fixtureICB(t, s, tc.path))
			h := sha256.New()
			buf := make([]byte, 1<<20)
			for _, w := range skel.Windows(e.size) {
				for off := w.Off; off < w.Off+w.Len; {
					p := buf[:min(int64(len(buf)), w.Off+w.Len-off)]
					n, err := e.readAt(im, p, off)
					if n != len(p) || err != nil && (!errors.Is(err, io.EOF) || off+int64(n) != e.size) {
						t.Fatalf("readAt(%d) = %d, %v", off, n, err)
					}
					h.Write(p)
					off += int64(n)
				}
			}
			if got := hex.EncodeToString(h.Sum(nil)); got != want {
				t.Errorf("window SHA-256 %s, want %s", got, want)
			}
		})
	}
}

// overwrite fills the sectors from n on with 0xFF, so that reading them
// as file data shows.
func overwrite(im *udftest.Image, n uint64, count int) {
	for i := range count {
		im.SetSector(n+uint64(i), bytes.Repeat([]byte{0xFF}, sectorSize))
	}
}

func TestReadAt_SparseType1And2(t *testing.T) {
	for _, typ := range []uint8{1, 2} {
		for _, form := range []int{udftest.FormShort, udftest.FormLong, udftest.FormExt} {
			f := udftest.File{
				Pattern: pattern, Size: 10*sectorSize + 300, ExtentBytes: 2 * sectorSize, Form: form,
				Sparse:     []udftest.Range{{Off: 0, Len: sectorSize}, {Off: 4 * sectorSize, Len: 3 * sectorSize}, {Off: 10 * sectorSize, Len: 300}},
				SparseType: typ,
			}
			im, lay, s := fileImage(t, f, false)
			loc := lay.Entries["f"]
			if typ == 1 { // allocated blocks hold garbage; they must not be read
				for i, x := range loc.DataSectors {
					if i == 0 || i == 3 || i == 4 || i == len(loc.DataSectors)-1 {
						overwrite(im, x, 1)
					}
				}
			}
			e := mustEntry(t, s, icbOf(lay))
			if e.size != f.Size {
				t.Errorf("type %d form %d: size %d", typ, form, e.size)
			}
			var zero int64
			for _, x := range e.ext {
				if x.pos < 0 {
					zero += x.length
				}
			}
			if zero != 4*sectorSize+300 {
				t.Errorf("type %d form %d: %d zero bytes in %+v", typ, form, zero, e.ext)
			}
			got := readAll(t, e, im)
			if want := f.Content(); !bytes.Equal(got, want) {
				t.Errorf("type %d form %d: data differs", typ, form)
			}
			if !bytes.Equal(got[:sectorSize], make([]byte, sectorSize)) || got[sectorSize] != pattern(sectorSize) {
				t.Errorf("type %d form %d: sparse head wrong", typ, form)
			}
		}
	}
}

func TestReadAt_ExtRecordedShorter(t *testing.T) {
	// An ext_ad contributes its Information Length to the file body
	// (ECMA-167 4/14.9.10, 4/12, Note 46), not its Extent Length: only the
	// recorded bytes are data, the rest of the extent is not.
	f := udftest.File{Pattern: pattern, Size: 3 * sectorSize, ExtentBytes: sectorSize, Form: udftest.FormExt}
	t.Run("extent longer than its information", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		n := lay.Entries["f"].Sector
		// The first extent claims two blocks, one of them recorded.
		patchRetag(im, n, feAD, append(u32(2*sectorSize), append(u32(sectorSize), u32(sectorSize)...)...))
		e := mustEntry(t, s, icbOf(lay))
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()) {
			t.Error("data differs")
		}
	})
	t.Run("last extent partly recorded", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		n := lay.Entries["f"].Sector
		im.Patch(n, feAD+2*20+4, append(u32(1000), u32(1000)...))
		patchRetag(im, n, feInfoLen, u64(2*sectorSize+1000))
		e := mustEntry(t, s, icbOf(lay))
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()[:2*sectorSize+1000]) {
			t.Error("data differs")
		}
		patchRetag(im, n, feInfoLen, u64(2*sectorSize+1001))
		s = mustSpace(t, im, im.Size()) // the block cache holds the entry as it was
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.9.10" {
			t.Errorf("Section %q", ce.Section)
		}
	})
	t.Run("partly recorded extent in the body", func(t *testing.T) {
		// Its information, 1000 bytes, is not a block multiple and it is
		// not last (ECMA-167 4/12.1).
		im, lay, s := fileImage(t, f, false)
		patchRetag(im, lay.Entries["f"].Sector, feAD+4, append(u32(1000), u32(1000)...))
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/12.1" {
			t.Errorf("Section %q", ce.Section)
		}
	})
}

func TestReadAt_Boundaries(t *testing.T) {
	const step = 3 * sectorSize
	f := udftest.File{Pattern: pattern, Size: 6*step + 1000, ExtentBytes: step}
	im, lay, s := fileImage(t, f, false)
	e := mustEntry(t, s, icbOf(lay))
	if len(e.ext) != 7 {
		t.Fatalf("%d extents, want 7", len(e.ext))
	}
	want := f.Content()
	for k := int64(1); k <= 6; k++ {
		b := k * step
		for _, r := range [][2]int64{{b - 5, 10}, {b - 1, 2}, {b, 1}, {b - 1, 1}, {b - step, 2 * step}, {b - 7, step + 14}} {
			off, n := r[0], min(r[1], f.Size-r[0])
			p := make([]byte, n)
			got, err := e.readAt(im, p, off)
			if got != len(p) || err != nil && !errors.Is(err, io.EOF) {
				t.Fatalf("readAt(%d, %d) = %d, %v", off, n, got, err)
			}
			if !bytes.Equal(p, want[off:off+n]) {
				t.Errorf("readAt(%d, %d) differs", off, n)
			}
		}
	}
	if got := readAll(t, e, im); !bytes.Equal(got, want) {
		t.Error("whole file differs")
	}
}

func TestReadAt_EOFContract(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 5000, ExtentBytes: sectorSize}
	im, lay, s := fileImage(t, f, false)
	e := mustEntry(t, s, icbOf(lay))
	want := f.Content()
	for off := int64(0); off <= 5100; off += 97 {
		for _, n := range []int{0, 1, 50, 2048, 6000} {
			p := make([]byte, n)
			got, err := e.readAt(im, p, off)
			if got < n && !errors.Is(err, io.EOF) {
				t.Fatalf("readAt(%d, %d) = %d, %v: short read without io.EOF", off, n, got, err)
			}
			if err != nil && !errors.Is(err, io.EOF) {
				t.Fatalf("readAt(%d, %d): %v", off, n, err)
			}
			if wantN := max(min(int64(n), 5000-off), 0); int64(got) != wantN {
				t.Fatalf("readAt(%d, %d) = %d, want %d", off, n, got, wantN)
			}
			if off < 5000 && !bytes.Equal(p[:got], want[off:off+int64(got)]) {
				t.Fatalf("readAt(%d, %d) data differs", off, n)
			}
		}
	}
	if n, err := e.readAt(im, make([]byte, 10), 5000); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("readAt at size = %d, %v; want 0, io.EOF", n, err)
	}
	if n, err := e.readAt(im, make([]byte, 10), 4990); n != 10 || err != nil {
		t.Errorf("readAt ending at size = %d, %v; want 10, nil", n, err)
	}
	n, err := e.readAt(im, make([]byte, 10), -1)
	if n != 0 || err == nil || errors.Is(err, io.EOF) || !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("readAt(-1) = %d, %v; want an fs.ErrInvalid error", n, err)
	}
}

func TestReadAt_ShortImage(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 3 * sectorSize}
	im, lay, s := fileImage(t, f, false)
	e := mustEntry(t, s, icbOf(lay))
	last := e.ext[0].pos + 2*sectorSize
	short := io.NewSectionReader(im, 0, last+100)
	n, err := e.readAt(short, make([]byte, 3*sectorSize), 0)
	if ce := wantCorrupt(t, err); !errors.Is(err, io.ErrUnexpectedEOF) || n != 2*sectorSize+100 || ce.Offset != last+100 {
		t.Errorf("n %d err %v", n, err)
	}
	n, err = e.readAt(nilShortReaderAt{im}, make([]byte, 3*sectorSize), 0)
	if ce := wantCorrupt(t, err); !errors.Is(err, io.ErrUnexpectedEOF) || n != 3*sectorSize-1 || ce.Section != "ECMA-167 3/8.7" {
		t.Errorf("short read without an error: n %d err %v", n, err)
	}
	boom := errors.New("boom")
	_, err = e.readAt(failReaderAt{err: boom}, make([]byte, 10), 0)
	if !errors.Is(err, boom) || errors.Is(err, ErrCorrupt) {
		t.Errorf("reader error %v, want it wrapped and not ErrCorrupt", err)
	}
}

// nilShortReaderAt returns one byte less than asked, with a nil error.
type nilShortReaderAt struct{ ra io.ReaderAt }

func (r nilShortReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, _ := r.ra.ReadAt(p[:len(p)-1], off)
	return n, nil
}

// mirrorDir builds a metadata volume whose root directory data spans
// several metadata blocks, with the Duplicate Metadata Flag as dup and
// the builder's FIDsPerBlockLimit as limit (0: FIDs cross blocks).
func mirrorDir(t *testing.T, dup bool, limit int) (*udftest.Image, *udftest.Layout, *space, []string) {
	t.Helper()
	files := manyNames(120)
	root := udftest.Dir{FIDsPerBlockLimit: limit}
	for _, n := range files {
		root.Children = append(root.Children, udftest.File{Name: n, Data: []byte(n)})
	}
	im, lay := buildImage(t, udftest.Spec{Metadata: true, DuplicateMetadata: dup, Root: root})
	return im, lay, mustSpace(t, im, im.Size()), files
}

func TestReadMirror(t *testing.T) {
	im, lay, s, _ := mirrorDir(t, true, 0)
	e := rootEntry(t, s)
	want := readAll(t, e, im)
	if e.size <= 2*sectorSize || !e.ext[0].meta {
		t.Fatalf("directory of %d bytes, extents %+v", e.size, e.ext)
	}
	// The second block of the directory data is lost in the Metadata File.
	im.SetSector(lay.PartitionSector(1, e.ext[0].block+1), nil)
	if got := readAll(t, e, im); bytes.Equal(got, want) {
		t.Fatal("damage not visible through the Metadata File")
	}
	p := bytes.Repeat([]byte{0xFF}, int(e.size-100))
	ok, err := s.readMirror(e, p, 100)
	if !ok || err != nil || !bytes.Equal(p, want[100:]) {
		t.Errorf("readMirror = %v, %v; data equal %v", ok, err, bytes.Equal(p, want[100:]))
	}

	// Shared allocation: the mirror is the same blocks, nothing to retry.
	_, _, s2, _ := mirrorDir(t, false, 0)
	e2 := rootEntry(t, s2)
	if ok, err := s2.readMirror(e2, make([]byte, 10), 0); ok || err != nil {
		t.Errorf("shared allocation: readMirror = %v, %v; want false, nil", ok, err)
	}
	// Data in a physical partition has no mirror.
	_, flay, ps := fileImage(t, udftest.File{Data: []byte("data")}, false)
	if ok, err := ps.readMirror(mustEntry(t, ps, icbOf(flay)), make([]byte, 4), 0); ok || err != nil {
		t.Errorf("physical: readMirror = %v, %v; want false, nil", ok, err)
	}
}
