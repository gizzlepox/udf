package udf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gizzlepox/udf/internal/cs0"
	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udftest"
)

// tagVersion is the Descriptor Version of the tags of a revision 2.50
// builder image (ECMA-167 3/7.2.2).
const tagVersion = 3

// pattern is a file pattern whose bytes differ from block to block and
// within a block, so a misplaced block or byte shows.
func pattern(off int64) byte { return byte(off*7 + off>>11) }

// fileImage builds an image whose root directory holds f under the name
// "f" and opens its address space.
func fileImage(t *testing.T, f udftest.File, meta bool) (*udftest.Image, *udftest.Layout, *space) {
	t.Helper()
	f.Name = "f"
	im, lay := buildImage(t, udftest.Spec{Metadata: meta, Root: udftest.Dir{Children: []udftest.Node{f}}})
	return im, lay, mustSpace(t, im, im.Size())
}

// icbOf is the long_ad of the ICB of the entry of the file "f" in lay
// (ECMA-167 4/14.4.5).
func icbOf(lay *udftest.Layout) desc.LongAD {
	loc := lay.Entries["f"]
	return desc.LongAD{Length: sectorSize, Location: desc.LBAddr{Block: loc.Block, Partition: loc.Partition}}
}

// mustEntry is readEntry that fails the test on an error.
func mustEntry(t *testing.T, s *space, icb desc.LongAD) *entry {
	t.Helper()
	e, err := s.readEntry(icb)
	if err != nil {
		t.Fatalf("readEntry(%+v): %v", icb.Location, err)
	}
	return e
}

// readAll reads the whole data of e from r in one call into a buffer
// filled with 0xFF, so bytes that readAt does not write show.
func readAll(t *testing.T, e *entry, r io.ReaderAt) []byte {
	t.Helper()
	b := bytes.Repeat([]byte{0xFF}, int(e.size))
	n, err := e.readAt(r, b, 0)
	if n != len(b) || err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("readAt(0) = %d, %v; size %d", n, err, e.size)
	}
	return b
}

// patchRetag overwrites bytes at off of sector n and recomputes the tag of
// the descriptor that starts the sector.
func patchRetag(im *udftest.Image, n uint64, off int, b []byte) {
	im.Patch(n, off, b)
	im.Retag(n, 0)
}

// u32 is v little-endian.
func u32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// u64 is v little-endian.
func u64(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }

// Byte positions in a File Entry (ECMA-167 figure 4/21) and its icbtag
// (figure 4/15), and of its Allocation Descriptors field when L_EA is 0.
const (
	feStrategy = 16 + 4
	feFileType = 16 + 11
	feFlags    = 16 + 18
	feInfoLen  = 56
	feAD       = 176
)

// fixtureICB walks the directories of a fixture from the root of the File
// Set Descriptor the Logical Volume Descriptor locates (ECMA-167 4/3.1)
// and returns the ICB of path. Directory data is read through readEntry
// and readAt and parsed with desc.ParseFID, each FID with the Tag Location
// of the block holding its first byte (4/7.2.8).
func fixtureICB(t *testing.T, s *space, path string) desc.LongAD {
	t.Helper()
	fs := s.vol.lvd.FileSet.Location
	blk, err := readFSD(s, fs.Partition, fs.Block)
	if err != nil {
		t.Fatalf("FSD: %v", err)
	}
	fsd, err := desc.ParseFSD(blk, fs.Block)
	if err != nil {
		t.Fatal(err)
	}
	icb := fsd.Root
	for name := range strings.SplitSeq(path, "/") {
		e := mustEntry(t, s, icb)
		if e.fileType != 4 {
			t.Fatalf("%s: parent has file type %d", path, e.fileType)
		}
		data := readAll(t, e, s.vol.rd.r)
		found := false
		for o := 0; o < len(data) && !found; {
			loc, ok := e.blockAt(int64(o))
			if !ok {
				t.Fatalf("%s: no block for directory byte %d", path, o)
			}
			f, err := desc.ParseFID(data[o:], loc)
			if err != nil {
				t.Fatalf("%s: FID at byte %d: %v", path, o, err)
			}
			o += f.Size
			if f.Characteristics&(desc.FIDParent|desc.FIDDeleted) != 0 {
				continue
			}
			n, err := cs0.Decode(f.Identifier)
			if err != nil {
				t.Fatal(err)
			}
			if n == name {
				icb, found = f.ICB, true
			}
		}
		if !found {
			t.Fatalf("%s: %s not found", path, name)
		}
	}
	return icb
}

func TestReadEntry_DVDVOB(t *testing.T) {
	im := openFixture(t, "dvd102_apple")
	s := mustSpace(t, im, im.Size)
	e := mustEntry(t, s, fixtureICB(t, s, "VIDEO_TS/VTS_01_1.VOB"))
	if e.size != 1073565696 {
		t.Errorf("size %d, want 1073565696", e.size)
	}
	if len(e.ext) != 1 || e.ext[0].off != 0 || e.ext[0].length < e.size || e.ext[0].pos <= 0 {
		t.Errorf("extents %+v, want one recorded extent from 0", e.ext)
	}
	if e.raw.Extended || e.raw.LenEA == 0 {
		t.Errorf("Extended %v L_EA %d, want a File Entry with extended attributes", e.raw.Extended, e.raw.LenEA)
	}
	if e.fileType != 5 || e.raw.AD != nil {
		t.Errorf("file type %d, AD bytes kept %v", e.fileType, e.raw.AD != nil)
	}
}

func TestReadEntry_BDLargeFile(t *testing.T) {
	im := openFixture(t, "bd250_imgburn")
	s := mustSpace(t, im, im.Size)
	e := mustEntry(t, s, fixtureICB(t, s, "BDMV/STREAM/00007.m2ts"))
	if e.size != 17884833792 || len(e.ext) != 17 || !e.raw.Extended {
		t.Errorf("size %d, %d extents, Extended %v; want 17884833792, 17, true", e.size, len(e.ext), e.raw.Extended)
	}
	checkExtentMap(t, e)
}

func TestReadEntry_WinisoLargeFile(t *testing.T) {
	im := openFixture(t, "bd250_winiso")
	s := mustSpace(t, im, im.Size)
	l := expectedListing(t, "bd250_winiso")
	var largest string
	var size int64
	for _, en := range l.Entries {
		if !en.Dir && en.Size > size {
			largest, size = en.Path, en.Size
		}
	}
	e := mustEntry(t, s, fixtureICB(t, s, largest))
	if e.size != 10710214656 || size != e.size || len(e.ext) != 10 || e.raw.Extended {
		t.Errorf("%s: size %d (listing %d), %d extents, Extended %v; want 10710214656, 10, false",
			largest, e.size, size, len(e.ext), e.raw.Extended)
	}
	checkExtentMap(t, e)
}

// checkExtentMap checks that the extents of e are contiguous from 0, cover
// its size and lie in physical space.
func checkExtentMap(t *testing.T, e *entry) {
	t.Helper()
	var off int64
	for i, x := range e.ext {
		if x.off != off || x.length <= 0 {
			t.Fatalf("extent %d %+v, want offset %d", i, x, off)
		}
		if x.pos < 0 || x.pos%sectorSize != 0 {
			t.Errorf("extent %d at %d, want a recorded block", i, x.pos)
		}
		off += x.length
	}
	if off < e.size {
		t.Errorf("extents cover %d bytes of %d", off, e.size)
	}
}

func TestReadEntry_Embedded(t *testing.T) {
	data := []byte("embedded file data, recorded in the Allocation Descriptors field")
	for _, ext := range []bool{false, true} {
		im, lay, s := fileImage(t, udftest.File{Data: data, Form: udftest.FormEmbedded, Extended: ext}, false)
		e := mustEntry(t, s, icbOf(lay))
		if !bytes.Equal(e.embedded, data) || e.ext != nil || e.size != int64(len(data)) {
			t.Fatalf("embedded %q ext %v size %d", e.embedded, e.ext, e.size)
		}
		if got := readAll(t, e, im); !bytes.Equal(got, data) {
			t.Errorf("read %q", got)
		}
		if b, ok := e.blockAt(3); !ok || b != lay.Entries["f"].Block {
			t.Errorf("blockAt(3) = %d %v, want the ICB block", b, ok)
		}
		if ext {
			continue
		}
		// Information Length must equal L_AD (design 6.6), on either side.
		for _, n := range []int{len(data) - 1, len(data) + 1} {
			patchRetag(im, lay.Entries["f"].Sector, feInfoLen, u64(uint64(n)))
			s := mustSpace(t, im, im.Size()) // the block cache holds the entry as it was
			_, err := s.readEntry(icbOf(lay))
			if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.6.8" {
				t.Errorf("information length %d: Section %q", n, ce.Section)
			}
		}
	}
}

func TestReadEntry_Forms(t *testing.T) {
	for _, tc := range []struct {
		name string
		form int
		meta bool
	}{
		{"short", udftest.FormShort, false},
		{"long", udftest.FormLong, false},
		{"ext", udftest.FormExt, false},
		{"long on a metadata volume", udftest.FormLong, true},
		{"ext on a metadata volume", udftest.FormExt, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := udftest.File{Pattern: pattern, Size: 5*sectorSize + 77, ExtentBytes: 2 * sectorSize, Form: tc.form}
			im, lay, s := fileImage(t, f, tc.meta)
			e := mustEntry(t, s, icbOf(lay))
			if got := e.raw.ICB.Form(); got != tc.form {
				t.Errorf("form %d", got)
			}
			loc := lay.Entries["f"]
			if len(e.ext) != len(loc.DataSectors) || len(e.ext) != 3 {
				t.Fatalf("%d extents, layout has %d", len(e.ext), len(loc.DataSectors))
			}
			for i, x := range e.ext {
				if x.pos != int64(loc.DataSectors[i])*sectorSize {
					t.Errorf("extent %d at %d, want sector %d", i, x.pos, loc.DataSectors[i])
				}
			}
			if e.addr != (desc.LBAddr{Block: loc.Block, Partition: loc.Partition}) || e.ref != loc.Partition {
				t.Errorf("addr %+v ref %d", e.addr, e.ref)
			}
			if got := readAll(t, e, im); !bytes.Equal(got, f.Content()) {
				t.Error("data differs")
			}
		})
	}
}

func TestReadEntry_AEDChain(t *testing.T) {
	for _, form := range []int{udftest.FormShort, udftest.FormLong, udftest.FormExt} {
		f := udftest.File{Pattern: pattern, Size: 10*sectorSize + 100, ExtentBytes: sectorSize, AEDEvery: 3, Form: form}
		im, lay, s := fileImage(t, f, false)
		if n := len(lay.Entries["f"].AEDSectors); n != 3 {
			t.Fatalf("builder wrote %d AEDs, want 3", n)
		}
		e := mustEntry(t, s, icbOf(lay))
		if len(e.ext) != 11 {
			t.Errorf("form %d: %d extents, want 11", form, len(e.ext))
		}
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()) {
			t.Errorf("form %d: data differs", form)
		}
	}
}

func TestReadEntry_AEDLoop(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 10*sectorSize + 100, ExtentBytes: sectorSize, AEDEvery: 3}
	im, lay, s := fileImage(t, f, false)
	aeds := lay.Entries["f"].AEDSectors
	// The second AED continues at the first instead of the third: its
	// type 3 short_ad follows its 3 extents (UDF 2.50 2.3.11).
	first := uint32(aeds[0] - uint64(lay.PartitionStart))
	patchRetag(im, aeds[1], 24+3*8+4, u32(first))
	start := time.Now()
	_, err := s.readEntry(icbOf(lay))
	wantCorrupt(t, err)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("loop detected after %v", d)
	}
}

// synthReaderAt serves the sectors from first on, as long as gen returns
// true for them, from gen, and every other sector from ra.
type synthReaderAt struct {
	ra    io.ReaderAt
	first uint64
	gen   func(n uint64, b []byte) bool // fills b (one zeroed sector)
}

func (s synthReaderAt) ReadAt(p []byte, off int64) (int, error) {
	done := 0
	for done < len(p) {
		pos := off + int64(done)
		n := uint64(pos / sectorSize)
		in := pos % sectorSize
		k := min(len(p)-done, int(sectorSize-in))
		blk := make([]byte, sectorSize)
		if n < s.first || !s.gen(n, blk) {
			got, err := s.ra.ReadAt(p[done:done+k], pos)
			done += got
			if err != nil {
				return done, err
			}
			continue
		}
		copy(p[done:done+k], blk[in:])
		done += k
	}
	return done, nil
}

// aedBlock encodes an Allocation Extent Descriptor at block loc holding ads
// (ECMA-167 4/14.5; UDF 2.50 2.3.11).
func aedBlock(b []byte, loc uint32, ads []byte) {
	binary.LittleEndian.PutUint32(b[20:], uint32(len(ads)))
	copy(b[24:], ads)
	udftest.Tag(desc.TagAED, tagVersion, loc, b, 8+len(ads))
}

func TestReadEntry_AEDLimit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		aeds   int // AEDs in the chain
		filler int // type 2 descriptors in each AED besides the type 3 one
		extra  int // more type 2 descriptors in the last AED
		ok     bool
	}{
		// Descriptors: 1 in the entry, filler+1 in each AED but the last,
		// filler+extra in the last: aeds*(filler+1)+extra in all.
		{"AEDs at the limit", maxAEDsPerFile, 0, 0, true},
		{"AEDs over the limit", maxAEDsPerFile + 1, 0, 0, false},
		{"descriptors at the limit", maxAllocDescriptors / 128, 127, 0, true},
		{"descriptors over the limit", maxAllocDescriptors / 128, 127, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const x = 64 // first block of the chain, past the data of the file
			im, lay := buildImage(t, udftest.Spec{
				Sectors: uint64(288 + x + tc.aeds + 64),
				Root:    udftest.Dir{Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("x")}}},
			})
			start := uint64(lay.PartitionStart)
			// The entry's only short_ad becomes a continuation to block x;
			// the file is empty, so only the descriptors matter.
			n := lay.Entries["f"].Sector
			im.Patch(n, feInfoLen, u64(0))
			patchRetag(im, n, feAD, udftest.ShortAD(sectorSize, 3, x))
			last := x + uint32(tc.aeds) - 1
			ra := synthReaderAt{ra: im, first: start + x, gen: func(n uint64, b []byte) bool {
				k := uint32(n - start)
				if k > last {
					return false
				}
				count := tc.filler
				if k == last {
					count += tc.extra
				}
				ads := bytes.Repeat(udftest.ShortAD(sectorSize, 2, 0), count)
				if k < last {
					ads = append(ads, udftest.ShortAD(sectorSize, 3, k+1)...)
				}
				aedBlock(b, k, ads)
				return true
			}}
			s := mustSpace(t, ra, im.Size())
			_, err := s.readEntry(icbOf(lay))
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if ce := wantCorrupt(t, err); ce.Reason != "limit" {
				t.Errorf("Reason %q, want limit", ce.Reason)
			}
		})
	}
}

// chainBlock is the partition block of the i-th direct entry of a strategy
// 4096 chain of a non-metadata image.
func chainBlock(lay *udftest.Layout, i int) uint32 {
	return uint32(lay.Entries["f"].Chain[i] - uint64(lay.PartitionStart))
}

// terminal encodes a Terminal Entry at block loc (ECMA-167 4/14.8).
func terminal(loc uint32) []byte {
	b := make([]byte, sectorSize)
	binary.LittleEndian.PutUint16(b[16+4:], 4096)
	b[16+11] = 11
	udftest.Tag(desc.TagTE, tagVersion, loc, b, 36-16)
	return b
}

// indirect encodes an Indirect Entry at block loc naming the ICB at block
// to of partition 0 (ECMA-167 4/14.7).
func indirect(loc, to uint32) []byte { return indirectIn(loc, to, 0, 2*sectorSize) }

// indirectIn encodes an Indirect Entry at block loc whose Indirect ICB is
// length bytes at block to of partition ref (ECMA-167 4/14.7).
func indirectIn(loc, to uint32, ref uint16, length uint32) []byte {
	b := make([]byte, sectorSize)
	binary.LittleEndian.PutUint16(b[16+4:], 4096)
	b[16+11] = 3
	copy(b[36:], udftest.LongAD(length, 0, to, ref))
	udftest.Tag(desc.TagIE, tagVersion, loc, b, 52-16)
	return b
}

func TestReadEntry_Strategy4096(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 3*sectorSize + 5, Strategy4096: 2}
	t.Run("last direct entry wins", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		if len(lay.Entries["f"].Chain) != 3 {
			t.Fatalf("chain %v", lay.Entries["f"].Chain)
		}
		e := mustEntry(t, s, icbOf(lay))
		if e.addr.Block != chainBlock(lay, 2) || e.size != f.Size {
			t.Fatalf("entry at block %d size %d, want block %d size %d", e.addr.Block, e.size, chainBlock(lay, 2), f.Size)
		}
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()) {
			t.Error("data differs")
		}
	})
	t.Run("Terminal Entry ends", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		b := chainBlock(lay, 0) + 1
		im.SetSector(uint64(lay.PartitionStart)+uint64(b), terminal(b))
		e := mustEntry(t, s, icbOf(lay))
		if e.addr.Block != chainBlock(lay, 0) || e.size != 0 {
			t.Errorf("entry at block %d size %d, want the first, superseded one", e.addr.Block, e.size)
		}
	})
	t.Run("unrecorded block ends", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		im.SetSector(uint64(lay.PartitionStart)+uint64(chainBlock(lay, 1)+1), nil)
		e := mustEntry(t, s, icbOf(lay))
		if e.addr.Block != chainBlock(lay, 1) || e.size != 0 {
			t.Errorf("entry at block %d size %d, want the second one", e.addr.Block, e.size)
		}
	})
	t.Run("Indirect ICB of length 0 ends", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		b := chainBlock(lay, 0) + 1
		im.SetSector(uint64(lay.PartitionStart)+uint64(b), indirectIn(b, chainBlock(lay, 1), 0, 0))
		e := mustEntry(t, s, icbOf(lay))
		if e.addr.Block != chainBlock(lay, 0) {
			t.Errorf("entry at block %d, want the first one", e.addr.Block)
		}
	})
	t.Run("unrecorded target ICB ends", func(t *testing.T) {
		// ECMA-167 4/8.10 Note 12: an Indirect Entry does not imply that
		// the ICB it names is recorded.
		im, lay, s := fileImage(t, f, false)
		im.SetSector(lay.Entries["f"].Chain[2], nil)
		e := mustEntry(t, s, icbOf(lay))
		if e.addr.Block != chainBlock(lay, 1) {
			t.Errorf("entry at block %d, want the second one", e.addr.Block)
		}
	})
	t.Run("unrecorded first ICB fails", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		im.SetSector(lay.Entries["f"].Chain[0], nil)
		_, err := s.readEntry(icbOf(lay))
		wantCorrupt(t, err)
	})
	t.Run("Terminal Entry verified", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		b := chainBlock(lay, 2) + 1
		im.SetSector(uint64(lay.PartitionStart)+uint64(b), terminal(b+1)) // wrong Tag Location
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/7.2.8" {
			t.Errorf("Section %q", ce.Section)
		}
	})
	t.Run("end of the partition ends", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{
			Sectors: 1000, Root: udftest.Dir{Children: []udftest.Node{func() udftest.File { g := f; g.Name = "f"; return g }()}},
		})
		s := mustSpace(t, im, im.Size())
		end := lay.PartitionLength - 1
		moveEntry(im, lay.Entries["f"].Chain[2], uint64(lay.PartitionStart)+uint64(end), end)
		b := chainBlock(lay, 1) + 1
		im.SetSector(uint64(lay.PartitionStart)+uint64(b), indirect(b, end))
		e := mustEntry(t, s, icbOf(lay))
		if e.addr.Block != end || e.size != f.Size {
			t.Errorf("entry at block %d size %d, want block %d", e.addr.Block, e.size, end)
		}
	})
	t.Run("end of the Metadata File ends", func(t *testing.T) {
		im, lay, s := fileImage(t, f, true)
		loc := lay.Entries["f"]
		end := lay.MetadataBlocks - 1
		moveEntry(im, loc.Chain[2], lay.PartitionSector(1, end), end)
		b := loc.Block + 3 // after the second direct entry
		im.SetSector(loc.Chain[1]+1, indirectIn(b, end, 1, 2*sectorSize))
		e := mustEntry(t, s, icbOf(lay))
		if e.addr != (desc.LBAddr{Block: end, Partition: 1}) || e.size != f.Size {
			t.Errorf("entry at %+v size %d, want metadata block %d", e.addr, e.size, end)
		}
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()) {
			t.Error("data differs")
		}
	})
	t.Run("other descriptor after an entry", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		b := chainBlock(lay, 1) + 1
		im.SetSector(uint64(lay.PartitionStart)+uint64(b), im.Sector(lay.Entries["f"].Chain[0]))
		im.Patch(uint64(lay.PartitionStart)+uint64(b), 12, u32(b))
		im.Retag(uint64(lay.PartitionStart)+uint64(b), 0)
		_, err := s.readEntry(icbOf(lay))
		wantCorrupt(t, err)
	})
}

// moveEntry copies the entry in sector from to sector to, with Tag
// Location loc.
func moveEntry(im *udftest.Image, from, to uint64, loc uint32) {
	b := im.Sector(from)
	udftest.Tag(binary.LittleEndian.Uint16(b), tagVersion, loc, b, int(binary.LittleEndian.Uint16(b[10:])))
	im.SetSector(to, b)
}

func TestReadEntry_Strategy4096Loop(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 100, Strategy4096: 2}
	im, lay, s := fileImage(t, f, false)
	b := chainBlock(lay, 2) + 1
	im.SetSector(uint64(lay.PartitionStart)+uint64(b), indirect(b, chainBlock(lay, 0)))
	_, err := s.readEntry(icbOf(lay))
	wantCorrupt(t, err)
}

func TestReadEntry_Strategy4096Limit(t *testing.T) {
	// The builder chain has one Indirect Entry and the patched Terminal
	// Entry a second; n synthesized ICBs add n-1 more: n+1 in all.
	for _, tc := range []struct {
		n  int
		ok bool
	}{{maxStrategy4096Hops - 1, true}, {maxStrategy4096Hops, false}} {
		const x = 64 // first block of the synthesized chain
		im, lay := buildImage(t, udftest.Spec{
			Sectors: uint64(288 + x + 2*tc.n + 64),
			Root: udftest.Dir{Children: []udftest.Node{
				udftest.File{Name: "f", Data: []byte("x"), Strategy4096: 1},
			}},
		})
		start := uint64(lay.PartitionStart)
		last := chainBlock(lay, 1)
		im.SetSector(start+uint64(last)+1, indirect(last+1, x))
		entry := im.Sector(lay.Entries["f"].Chain[1])
		crcLen := int(binary.LittleEndian.Uint16(entry[10:]))
		end := x + 2*uint32(tc.n) // first block after the synthesized ICBs
		ra := synthReaderAt{ra: im, first: start + x, gen: func(n uint64, b []byte) bool {
			k := uint32(n - start)
			switch {
			case k >= end-1: // the block after the last direct entry is unrecorded
				return false
			case (k-x)%2 == 0:
				copy(b, entry)
				udftest.Tag(desc.TagFE, tagVersion, k, b, crcLen)
			default:
				copy(b, indirect(k, k+1))
			}
			return true
		}}
		s := mustSpace(t, ra, im.Size())
		e, err := s.readEntry(icbOf(lay))
		if tc.ok {
			if err != nil || e.addr.Block != end-2 {
				t.Errorf("%d Indirect Entries: %v, want the entry at block %d", tc.n+1, err, end-2)
			}
			continue
		}
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("Reason %q, want limit", ce.Reason)
		}
	}
}

func TestReadEntry_Strategy1Unsupported(t *testing.T) {
	for _, st := range []uint16{0, 1, 2, 3, 5, 4097} {
		im, lay, s := fileImage(t, udftest.File{Data: []byte("x")}, false)
		patchRetag(im, lay.Entries["f"].Sector, feStrategy, binary.LittleEndian.AppendUint16(nil, st))
		_, err := s.readEntry(icbOf(lay))
		wantUnsupported(t, err, "ICB strategy type")
	}
}

func TestReadEntry_InfoLengthBeyondExtents(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 2*sectorSize + 10}
	im, lay, s := fileImage(t, f, false)
	// The extent is 4106 bytes; an Information Length up to it is fine.
	patchRetag(im, lay.Entries["f"].Sector, feInfoLen, u64(2*sectorSize+10))
	mustEntry(t, s, icbOf(lay))
	patchRetag(im, lay.Entries["f"].Sector, feInfoLen, u64(2*sectorSize+11))
	s = mustSpace(t, im, im.Size()) // the block cache holds the entry as it was
	_, err := s.readEntry(icbOf(lay))
	if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.9.10" {
		t.Errorf("Section %q", ce.Section)
	}
	patchRetag(im, lay.Entries["f"].Sector, feInfoLen, u64(1<<63))
	_, err = s.readEntry(icbOf(lay))
	wantCorrupt(t, err)
}

func TestReadEntry_MidExtentNotBlockMultiple(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 3 * sectorSize, ExtentBytes: sectorSize}
	t.Run("body", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		patchRetag(im, lay.Entries["f"].Sector, feAD, u32(2000))
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/12.1" {
			t.Errorf("Section %q", ce.Section)
		}
	})
	t.Run("tail after the last body extent", func(t *testing.T) {
		// File Body ending in a 2000 byte extent, File Tail of one
		// allocated and unrecorded extent (ECMA-167 figure 4/8).
		im, lay, s := fileImage(t, f, false)
		n := lay.Entries["f"].Sector
		im.Patch(n, feAD+8, u32(2000))
		im.Patch(n, feAD+16, u32(1<<30|sectorSize))
		patchRetag(im, n, feInfoLen, u64(sectorSize+2000))
		e := mustEntry(t, s, icbOf(lay))
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()[:sectorSize+2000]) {
			t.Error("data differs")
		}
	})
}

func TestReadEntry_ExtentOutsidePartition(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 2 * sectorSize}
	t.Run("short_ad", func(t *testing.T) {
		im, lay, s := fileImage(t, f, false)
		patchRetag(im, lay.Entries["f"].Sector, feAD+4, u32(lay.PartitionLength-1))
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 3/8.8.1" {
			t.Errorf("Section %q", ce.Section)
		}
	})
	t.Run("long_ad partition", func(t *testing.T) {
		f := f
		f.Form = udftest.FormLong
		im, lay, s := fileImage(t, f, false)
		patchRetag(im, lay.Entries["f"].Sector, feAD+8, []byte{5, 0})
		_, err := s.readEntry(icbOf(lay))
		wantCorrupt(t, err)
	})
	t.Run("metadata partition", func(t *testing.T) {
		f := f
		f.Form = udftest.FormLong
		im, lay, s := fileImage(t, f, true)
		// The extent moves to the end of the Metadata File.
		at := lay.MetadataBlocks - 1
		patchRetag(im, lay.Entries["f"].Sector, feAD+4, append(u32(at), 1, 0))
		_, err := s.readEntry(icbOf(lay))
		wantCorrupt(t, err)
	})
}

func TestReadEntry_MetadataExtent(t *testing.T) {
	// A long_ad of a file naming the metadata partition is accepted and
	// split at the runs of the Metadata File, so every pos is physical.
	f := udftest.File{Pattern: pattern, Size: 3 * sectorSize, Form: udftest.FormLong}
	f.Name = "f"
	kids := []udftest.Node{f}
	for i := range 40 { // 40 more entries make the Metadata File longer than one 32 block run
		kids = append(kids, udftest.File{Name: "g" + strconv.Itoa(i), Data: []byte("g")})
	}
	im, lay := buildImage(t, udftest.Spec{Metadata: true, MetadataExtents: 2, Root: udftest.Dir{Children: kids}})
	if len(lay.MetadataRuns) < 2 {
		t.Fatalf("metadata runs %+v, want 2", lay.MetadataRuns)
	}
	s := mustSpace(t, im, im.Size())
	r0, r1 := lay.MetadataRuns[0], lay.MetadataRuns[1]
	at := r0.Blocks - 1 // the last block of the first run
	patchRetag(im, lay.Entries["f"].Sector, feAD+4, append(u32(at), 1, 0))
	e := mustEntry(t, s, icbOf(lay))
	want := []extent{
		{off: 0, length: sectorSize, pos: int64(uint64(lay.PartitionStart)+uint64(r0.Start+at)) * sectorSize, block: at, meta: true},
		{off: sectorSize, length: 2 * sectorSize, pos: int64(uint64(lay.PartitionStart)+uint64(r1.Start)) * sectorSize, block: at + 1, meta: true},
	}
	if len(e.ext) != len(want) || e.ext[0] != want[0] || e.ext[1] != want[1] {
		t.Fatalf("extents %+v, want %+v", e.ext, want)
	}
	got := readAll(t, e, im)
	b, err := s.readBlocks(1, at, 3)
	if err != nil || !bytes.Equal(got, b) {
		t.Errorf("data differs from the metadata blocks (%v)", err)
	}
}

func TestEntry_MetadataExtentsBounded(t *testing.T) {
	// A descriptor in the metadata partition becomes one extent per run of
	// the Metadata File it crosses, so the extents of a file, and not only
	// its descriptors, are bounded (design 9). Runs that read as zeros
	// count, and so do extents in the physical partition.
	_, lay, s := fileImage(t, udftest.File{Data: []byte("x")}, true)
	sec := uint64(lay.PartitionStart)
	s.meta.main = []run{
		{fileOff: 0, length: sectorSize, sector: sec},
		{fileOff: sectorSize, length: sectorSize, zero: true},
		{fileOff: 2 * sectorSize, length: sectorSize, sector: sec + 2},
	}
	s.meta.mirrorOnly = false
	check := func(name string, err error, ok bool) {
		t.Helper()
		if ok {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			return
		}
		ce := wantCorrupt(t, err)
		if ce.Reason != "limit" || ce.Section != "ECMA-167 4/12" || ce.Structure != "File Entry" || ce.Offset != 7 {
			t.Errorf("%s: error %+v, want the File Entry limit at offset 7", name, ce)
		}
	}
	for limit := 1; limit <= 3; limit++ {
		m := &extentMap{s: s, limit: limit, name: "File Entry", off: 7}
		check("metadata, limit "+strconv.Itoa(limit), m.recorded(s.meta.ref, 0, 0, 3*sectorSize), limit == 3)
	}
	m := &extentMap{s: s, limit: 1, name: "File Entry", off: 7}
	check("first physical extent", m.recorded(s.meta.physRef, 0, 0, sectorSize), true)
	check("second physical extent", m.recorded(s.meta.physRef, 2, sectorSize, sectorSize), false)
	m = &extentMap{s: s, limit: 1, name: "File Entry", off: 7}
	check("recorded extent", m.push(extent{length: sectorSize, pos: 0}), true)
	check("zero extent", m.zero(sectorSize, sectorSize), false)
	m = &extentMap{s: s, limit: 1, name: "File Entry", off: 7}
	check("first zero extent", m.zero(0, sectorSize), true)
	check("adjacent zero range", m.zero(sectorSize, sectorSize), true)
	if len(m.ext) != 1 || m.ext[0].length != 2*sectorSize {
		t.Errorf("merged zero extents %+v, want one of %d bytes", m.ext, 2*sectorSize)
	}
}

func TestReadEntry_BadForm(t *testing.T) {
	for form := uint16(4); form <= 7; form++ {
		im, lay, s := fileImage(t, udftest.File{Data: []byte("x")}, false)
		patchRetag(im, lay.Entries["f"].Sector, feFlags, binary.LittleEndian.AppendUint16(nil, form))
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.6.8" {
			t.Errorf("form %d: Section %q", form, ce.Section)
		}
	}
}

func TestReadEntry_Transformed(t *testing.T) {
	im, lay, s := fileImage(t, udftest.File{Data: []byte("x")}, false)
	patchRetag(im, lay.Entries["f"].Sector, feFlags, binary.LittleEndian.AppendUint16(nil, 1<<11))
	_, err := s.readEntry(icbOf(lay))
	if ue := wantUnsupported(t, err, "transformed file data"); ue.Section != "ECMA-167 4/14.6.8" {
		t.Errorf("Section %q", ue.Section)
	}
}

func TestReadEntry_ExtInfoTransformed(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 2 * sectorSize, ExtentBytes: sectorSize, Form: udftest.FormExt}
	for _, tc := range []struct {
		name           string
		typ            uint32
		recorded, info uint32
		ok             bool
	}{
		{"info beyond extent", 0, sectorSize, 2 * sectorSize, false},
		{"info below recorded", 0, sectorSize, 100, false},
		{"recorded and info equal", 0, sectorSize, sectorSize, true},
		{"not recorded, info counts", 1, 0, 5 * sectorSize, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			im, lay, s := fileImage(t, f, false)
			ad := append(u32(tc.typ<<30|sectorSize), u32(tc.recorded)...)
			patchRetag(im, lay.Entries["f"].Sector, feAD, append(ad, u32(tc.info)...))
			_, err := s.readEntry(icbOf(lay))
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if ue := wantUnsupported(t, err, "transformed extent"); ue.Section != "ECMA-167 4/14.14.3.3" {
				t.Errorf("Section %q", ue.Section)
			}
		})
	}
}

func TestReadEntry_RealTime(t *testing.T) {
	im, lay, s := fileImage(t, udftest.File{Data: []byte("real time"), FileType: 249}, false)
	e := mustEntry(t, s, icbOf(lay))
	if e.fileType != 249 || e.size != 9 {
		t.Fatalf("file type %d size %d", e.fileType, e.size)
	}
	_, err := e.readAt(im, make([]byte, 9), 0)
	if ue := wantUnsupported(t, err, "real-time file data"); ue.Section != "UDF 2.50 2.3.5.2.1" {
		t.Errorf("Section %q", ue.Section)
	}
}

func TestReadEntry_FileTypes(t *testing.T) {
	for typ := range 256 {
		im, lay, s := fileImage(t, udftest.File{Data: []byte("x")}, false)
		patchRetag(im, lay.Entries["f"].Sector, feFileType, []byte{byte(typ)})
		_, err := s.readEntry(icbOf(lay))
		switch typ {
		case 0, 4, 5, 6, 7, 9, 10, 12, 249:
			if err != nil {
				t.Errorf("type %d: %v", typ, err)
			}
		default:
			if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.6.6" && ce.Section != "UDF 2.50 2.3.5.2" {
				t.Errorf("type %d: Section %q", typ, ce.Section)
			}
		}
	}
}

func TestReadEntry_AEDPartition(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 4 * sectorSize, ExtentBytes: sectorSize, AEDEvery: 2, Form: udftest.FormLong}
	t.Run("metadata volume", func(t *testing.T) {
		// A type 3 descriptor identifies an extent in the partition it is
		// recorded in (UDF 2.50 2.3.10 NOTE on Metadata Partition Maps).
		im, lay, s := fileImage(t, f, true)
		patchRetag(im, lay.Entries["f"].Sector, feAD+2*16+8, []byte{0, 0})
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.3.10" {
			t.Errorf("Section %q", ce.Section)
		}
	})
	t.Run("physical volume", func(t *testing.T) {
		// Without one the long_ad names its partition (ECMA-167 4/14.14.2).
		im, lay, s := fileImage(t, f, false)
		patchRetag(im, lay.Entries["f"].Sector, feAD+2*16+8, []byte{1, 0})
		_, err := s.readEntry(icbOf(lay))
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 3/8.8" {
			t.Errorf("Section %q", ce.Section)
		}
	})
}

func TestReadEntry_InfoInsideLastExtent(t *testing.T) {
	for _, tc := range []struct{ size, info int64 }{
		{2*sectorSize + 10, 2*sectorSize + 5},
		{2*sectorSize + 10, sectorSize},
		{2*sectorSize + 10, 100},
		{2*sectorSize + 10, 1},
		{2 * sectorSize, 3000},
		{2 * sectorSize, 0},
	} {
		f := udftest.File{Pattern: pattern, Size: tc.size}
		im, lay, s := fileImage(t, f, false)
		patchRetag(im, lay.Entries["f"].Sector, feInfoLen, u64(uint64(tc.info)))
		e := mustEntry(t, s, icbOf(lay))
		if e.size != tc.info || tc.info > 0 && len(e.ext) != 1 {
			t.Fatalf("info %d of %d: size %d, extents %+v", tc.info, tc.size, e.size, e.ext)
		}
		if got := readAll(t, e, im); !bytes.Equal(got, f.Content()[:tc.info]) {
			t.Errorf("info %d of %d: data differs", tc.info, tc.size)
		}
	}
}

func TestBlockAt_InsideExtent(t *testing.T) {
	f := udftest.File{Pattern: pattern, Size: 5 * sectorSize, ExtentBytes: 3 * sectorSize}
	_, lay, s := fileImage(t, f, false)
	e := mustEntry(t, s, icbOf(lay))
	first := uint32(lay.Entries["f"].DataSectors[0] - uint64(lay.PartitionStart))
	second := uint32(lay.Entries["f"].DataSectors[1] - uint64(lay.PartitionStart))
	for _, tc := range []struct {
		off  int64
		want uint32
	}{{0, first}, {sectorSize + 40, first + 1}, {3*sectorSize - 1, first + 2}, {3 * sectorSize, second}, {4*sectorSize + 7, second + 1}} {
		if b, ok := e.blockAt(tc.off); !ok || b != tc.want {
			t.Errorf("blockAt(%d) = %d %v, want %d", tc.off, b, ok, tc.want)
		}
	}
	if _, ok := e.blockAt(5 * sectorSize); ok {
		t.Error("blockAt(size) ok")
	}
}
