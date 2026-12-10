package skel

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
)

func sector(b byte) []byte { return bytes.Repeat([]byte{b}, SectorSize) }

func testImage() *Image {
	return &Image{
		Size: 100 * SectorSize,
		Stored: map[uint64][]byte{
			0: sector(1), 1: sector(2), 2: sector(3), 40: sector(9),
		},
		Stamps: []Run{{Start: 10, Count: 20}, {Start: 60, Count: 3}},
	}
}

func TestSkel_RoundTrip(t *testing.T) {
	im := testImage()
	var buf bytes.Buffer
	if err := im.Write(&buf); err != nil {
		t.Fatal(err)
	}
	got, err := Read(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got.Size != im.Size {
		t.Errorf("size %d, want %d", got.Size, im.Size)
	}
	if !slices.Equal(got.Stamps, im.Stamps) {
		t.Errorf("stamps %v, want %v", got.Stamps, im.Stamps)
	}
	if len(got.Stored) != len(im.Stored) {
		t.Fatalf("%d stored sectors, want %d", len(got.Stored), len(im.Stored))
	}
	for s, b := range im.Stored {
		if !bytes.Equal(got.Stored[s], b) {
			t.Errorf("stored sector %d differs", s)
		}
	}
	var again bytes.Buffer
	if err := got.Write(&again); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again.Bytes(), buf.Bytes()) {
		t.Error("Write is not deterministic over a round trip")
	}
	path := filepath.Join(t.TempDir(), "x.skel.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
}

// raw encodes a skeleton field by field, so Read can be fed invalid ones.
type raw struct {
	magic      string
	size       uint64
	sectorSize uint32
	stride     uint32
	edge       uint32
	stored     [][2]uint64 // start, count; every sector filled with 0xAA
	stamps     [][2]uint64
	trailing   []byte
}

func (r raw) bytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString(r.magic)
	le := binary.LittleEndian
	b.Write(le.AppendUint64(nil, r.size))
	b.Write(le.AppendUint32(nil, r.sectorSize))
	b.Write(le.AppendUint32(nil, r.stride))
	b.Write(le.AppendUint32(nil, r.edge))
	b.Write(le.AppendUint32(nil, uint32(len(r.stored))))
	for _, s := range r.stored {
		b.Write(le.AppendUint64(nil, s[0]))
		b.Write(le.AppendUint32(nil, uint32(s[1])))
		b.Write(bytes.Repeat([]byte{0xAA}, int(s[1])*SectorSize))
	}
	b.Write(le.AppendUint32(nil, uint32(len(r.stamps))))
	for _, s := range r.stamps {
		b.Write(le.AppendUint64(nil, s[0]))
		b.Write(le.AppendUint64(nil, s[1]))
	}
	b.Write(r.trailing)
	var z bytes.Buffer
	zw := gzip.NewWriter(&z)
	if _, err := zw.Write(b.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return z.Bytes()
}

func validRaw() raw {
	return raw{
		magic: "UDFSKEL1", size: 100 * SectorSize, sectorSize: SectorSize, stride: 1,
		stored: [][2]uint64{{0, 2}, {5, 1}}, stamps: [][2]uint64{{10, 5}, {20, 80}},
	}
}

func TestSkel_ReadRejects(t *testing.T) {
	if _, err := Read(bytes.NewReader(validRaw().bytes(t))); err != nil {
		t.Fatalf("valid raw skeleton rejected: %v", err)
	}
	var buf bytes.Buffer
	if err := testImage().Write(&buf); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader(buf.Bytes()[:buf.Len()/2])); err == nil {
		t.Error("truncated skeleton accepted")
	}
	if _, err := Read(bytes.NewReader([]byte("not gzip"))); err == nil {
		t.Error("non-gzip input accepted")
	}
	for name, mod := range map[string]func(*raw){
		"magic":                 func(r *raw) { r.magic = "UDFSKEL0" },
		"sector size":           func(r *raw) { r.sectorSize = 512 },
		"stride 0":              func(r *raw) { r.stride = 0 },
		"stride 256":            func(r *raw) { r.stride = 256 },
		"edge 32":               func(r *raw) { r.edge = 32 },
		"stored past end":       func(r *raw) { r.stored = append(r.stored, [2]uint64{99, 2}) },
		"stored start past end": func(r *raw) { r.stored = append(r.stored, [2]uint64{1 << 40, 1}) },
		"stored empty run":      func(r *raw) { r.stored = append(r.stored, [2]uint64{50, 0}) },
		"stored unsorted":       func(r *raw) { r.stored = [][2]uint64{{5, 1}, {0, 2}} },
		"stored overlapping":    func(r *raw) { r.stored = [][2]uint64{{0, 2}, {1, 1}} },
		"stored duplicate":      func(r *raw) { r.stored = [][2]uint64{{5, 1}, {5, 1}} },
		"stamp past end":        func(r *raw) { r.stamps = [][2]uint64{{10, 5}, {20, 81}} },
		"stamp count overflow":  func(r *raw) { r.stamps = [][2]uint64{{10, ^uint64(0)}} },
		"stamp empty run":       func(r *raw) { r.stamps = [][2]uint64{{10, 0}} },
		"stamp unsorted":        func(r *raw) { r.stamps = [][2]uint64{{20, 80}, {10, 5}} },
		"stamp overlapping":     func(r *raw) { r.stamps = [][2]uint64{{10, 5}, {14, 5}} },
		"stamp duplicate":       func(r *raw) { r.stamps = [][2]uint64{{10, 5}, {10, 5}} },
		"stamp over stored":     func(r *raw) { r.stamps = [][2]uint64{{4, 3}} },
		"trailing data":         func(r *raw) { r.trailing = []byte{0} },
	} {
		r := validRaw()
		mod(&r)
		if _, err := Read(bytes.NewReader(r.bytes(t))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSkel_ReadAtClasses(t *testing.T) {
	im := testImage()
	read := func(off int64, n int) []byte {
		t.Helper()
		p := make([]byte, n)
		got, err := im.ReadAt(p, off)
		if got != n || err != nil {
			t.Fatalf("ReadAt(%d, %d) = %d, %v", off, n, got, err)
		}
		return p
	}
	stamp := func(s uint64) []byte {
		b := make([]byte, SectorSize)
		Stamp(s, b)
		return b
	}
	if !bytes.Equal(read(2*SectorSize, SectorSize), sector(3)) {
		t.Error("stored sector")
	}
	// Every sector of a stamp run reads as its stamp.
	for _, s := range []uint64{10, 11, 12, 17, 28, 29, 60, 61, 62} {
		if !im.Stamped(s) || !bytes.Equal(read(int64(s)*SectorSize, SectorSize), stamp(s)) {
			t.Errorf("sector %d should read as its stamp", s)
		}
	}
	for _, s := range []uint64{3, 5, 9, 30, 32, 50, 59, 63, 99} {
		if im.Stamped(s) {
			t.Errorf("sector %d outside every run stamped", s)
		}
	}
	if !bytes.Equal(read(50*SectorSize, SectorSize), make([]byte, SectorSize)) {
		t.Error("sector outside runs not zero")
	}
	// Partial reads across a sector boundary and within a sector.
	if got := read(3*SectorSize-5, 5); !bytes.Equal(got, sector(3)[SectorSize-5:]) {
		t.Error("partial tail of stored sector")
	}
	got := read(10*SectorSize-3, 3+10)
	if !bytes.Equal(got[:3], make([]byte, 3)) || !bytes.Equal(got[3:], stamp(10)[:10]) {
		t.Error("read across zero to stamp boundary")
	}
	if got := read(11*SectorSize+100, 50); !bytes.Equal(got, stamp(11)[100:150]) {
		t.Error("partial read inside a stamped sector")
	}
	// End of image.
	p := make([]byte, 10)
	n, err := im.ReadAt(p, im.Size-4)
	if n != 4 || !errors.Is(err, io.EOF) {
		t.Errorf("ReadAt at end = %d, %v, want 4, EOF", n, err)
	}
	if n, err = im.ReadAt(p, im.Size); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("ReadAt past end = %d, %v", n, err)
	}
	if _, err = im.ReadAt(p, -1); err == nil {
		t.Error("negative offset accepted")
	}
}

func TestStamp_Deterministic(t *testing.T) {
	// SplitMix64 outputs for seeds 0 and 1, computed from the constants of
	// the algorithm (golden gamma 0x9E3779B97F4A7C15 and the two multipliers).
	vectors := []struct {
		seed uint64
		w    [2]uint64
	}{
		{0, [2]uint64{0xe220a8397b1dcdaf, 0x6e789e6aa1b965f4}},
		{1, [2]uint64{0x910a2dec89025cc1, 0xbeeb8da1658eec67}},
	}
	for _, v := range vectors {
		b := make([]byte, SectorSize)
		Stamp(v.seed, b)
		for i, w := range v.w {
			if got := binary.LittleEndian.Uint64(b[8*i:]); got != w {
				t.Errorf("seed %d word %d = %#x, want %#x", v.seed, i, got, w)
			}
		}
		again := make([]byte, SectorSize)
		Stamp(v.seed, again)
		if !bytes.Equal(b, again) {
			t.Errorf("seed %d not deterministic", v.seed)
		}
	}
	a, b := make([]byte, SectorSize), make([]byte, SectorSize)
	Stamp(7, a)
	Stamp(8, b)
	if bytes.Equal(a, b) {
		t.Error("distinct seeds give equal stamps")
	}
}

func TestWindows_Table(t *testing.T) {
	const mib, gib = 1 << 20, 1 << 30
	tests := []struct {
		size int64
		want []Range
	}{
		{0, nil},
		{1 * mib, []Range{{0, 1 * mib}}},
		{64 * mib, []Range{{0, 64 * mib}}},
		{1 * gib, []Range{{0, 64 * mib}, {1*gib - mib, mib}}},
		// k = 1 satisfies 1 GiB < size; its window is clipped to the file and
		// merged with the last MiB.
		{1*gib + 1, []Range{{0, 64 * mib}, {1*gib - mib, mib + 1}}},
		// 17884833792 is a little above 16 GiB: k = 1 to 16, then the last MiB.
		{17884833792, func() []Range {
			r := []Range{{0, 64 * mib}}
			for k := int64(1); k <= 16; k++ {
				r = append(r, Range{k*gib - mib, 2 * mib})
			}
			return append(r, Range{17884833792 - mib, mib})
		}()},
	}
	for _, tc := range tests {
		got := Windows(tc.size)
		if !slices.Equal(got, tc.want) {
			t.Errorf("Windows(%d) = %v, want %v", tc.size, got, tc.want)
		}
	}
}

func TestMaterialize_Sparse(t *testing.T) {
	im := &Image{
		Size:   1 << 30,
		Stored: map[uint64][]byte{0: sector(5), 7: sector(6)},
		Stamps: []Run{{Start: 1000, Count: 1000}},
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "m.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := im.Materialize(f); err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != im.Size {
		t.Fatalf("size %d, want %d", st.Size(), im.Size)
	}
	// The file reads back as the logical image.
	for _, s := range []uint64{0, 7, 8, 1000, 1031, 1032, 1256, 1967, 1968, 1999, 2000, 500000} {
		want, got := make([]byte, SectorSize), make([]byte, SectorSize)
		if _, err := im.ReadAt(want, int64(s)*SectorSize); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ReadAt(got, int64(s)*SectorSize); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("sector %d differs after Materialize", s)
		}
	}
	if runtime.GOOS != "linux" {
		t.Skip("block count check is Linux only")
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("no Stat_t")
	}
	// 2 stored and 1000 stamped sectors: about 2 MiB of data.
	if used := sys.Blocks * 512; used > 16<<20 {
		t.Errorf("file uses %d bytes on disk for a 1 GiB image, want sparse", used)
	}
}
