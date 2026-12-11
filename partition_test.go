package udf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
	"github.com/gizzlepox/udf/internal/udftest"
)

// openSpace runs readVolume and newSpace on an image.
func openSpace(t *testing.T, im interface {
	ReadAt(p []byte, off int64) (int, error)
}, size int64,
) (*space, error) {
	t.Helper()
	v, err := openVolume(t, im, size)
	if err != nil {
		t.Fatalf("readVolume: %v", err)
	}
	return newSpace(v)
}

// mustSpace is openSpace that fails the test on an error.
func mustSpace(t *testing.T, im interface {
	ReadAt(p []byte, off int64) (int, error)
}, size int64,
) *space {
	t.Helper()
	s, err := openSpace(t, im, size)
	if err != nil {
		t.Fatalf("newSpace: %v", err)
	}
	return s
}

// checkFSD is a readDescriptor check for a File Set Descriptor.
func checkFSD(blk []byte, loc uint32) error {
	_, err := desc.ParseFSD(blk, loc)
	return err
}

// readFSD reads the File Set Descriptor at block b of partition ref.
func readFSD(s *space, ref uint16, b uint32) ([]byte, error) {
	return s.readDescriptor(ref, b, "File Set Descriptor", "ECMA-167 4/14.1", checkFSD)
}

// metaSpec is a metadata volume with a few entries.
func metaSpec(duplicate bool) udftest.Spec {
	return udftest.Spec{
		Metadata: true, DuplicateMetadata: duplicate,
		Root: udftest.Dir{Children: []udftest.Node{
			udftest.Dir{Name: "d", Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("data")}}},
			udftest.File{Name: "g", Data: make([]byte, 5000)},
		}},
	}
}

// mirrorSector maps metadata block m through the Mirror File runs of lay.
func mirrorSector(lay *udftest.Layout, m uint32) uint64 {
	for _, r := range lay.MirrorRuns {
		if m < r.Blocks {
			return uint64(lay.PartitionStart) + uint64(r.Start+m)
		}
		m -= r.Blocks
	}
	panic("block beyond the mirror")
}

func TestSpace_DVDPhysical(t *testing.T) {
	for _, name := range []string{"dvd102_apple", "dvd102_vso"} {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			s := mustSpace(t, im, im.Size)
			if len(s.maps) != 1 || s.maps[0].kind != pmapPhysical || s.meta != nil {
				t.Fatalf("maps %+v meta %v, want one physical map", s.maps, s.meta)
			}
			pd := s.vol.pds[s.maps[0].number]
			if s.maps[0].start != pd.Start || s.maps[0].length != pd.Length {
				t.Errorf("map start %d length %d, PD %d %d", s.maps[0].start, s.maps[0].length, pd.Start, pd.Length)
			}
			n, err := s.sectorOf(0, 0)
			if err != nil || n != uint64(pd.Start) {
				t.Errorf("sectorOf(0, 0) = %d, %v, want %d", n, err, pd.Start)
			}
			blk, err := readFSD(s, 0, 0)
			if err != nil {
				t.Fatalf("FSD: %v", err)
			}
			if tag, _ := desc.ParseTag(blk); tag.Location != 0 {
				t.Errorf("FSD tag location %d, want 0", tag.Location)
			}
		})
	}
}

func TestSpace_BDMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  uint64
	}{{"bd250_imgburn", 32}, {"bd250_winiso", 31}} {
		t.Run(tc.name, func(t *testing.T) {
			im := openFixture(t, tc.name)
			s := mustSpace(t, im, im.Size)
			if s.meta == nil || s.meta.ref != 1 || s.meta.physRef != 0 {
				t.Fatalf("meta %+v, want metadata partition 1 over 0", s.meta)
			}
			if !s.meta.duplicate || s.meta.mirrorOnly {
				t.Errorf("duplicate %v mirrorOnly %v, want true false", s.meta.duplicate, s.meta.mirrorOnly)
			}
			start := uint64(s.maps[0].start)
			n, err := s.sectorOf(1, 0)
			if err != nil || n != start+tc.off {
				t.Errorf("sectorOf(1, 0) = %d, %v, want %d", n, err, start+tc.off)
			}
			if _, err := readFSD(s, 1, 0); err != nil {
				t.Fatalf("FSD: %v", err)
			}
			mn, err := s.sectorOfMirror(1, 0)
			if err != nil || mn == n {
				t.Errorf("sectorOfMirror(1, 0) = %d, %v; main %d", mn, err, n)
			}
			b, err := s.readBlocks(1, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			m, err := s.readBlocks(0, uint32(mn-start), 1)
			if err != nil || !bytes.Equal(b, m) {
				t.Errorf("mirror copy of block 0 differs (%v)", err)
			}
		})
	}
}

// metadataFileTag returns the tag identifier of the Metadata File entry of
// a fixture.
func metadataFileTag(t *testing.T, name string) uint16 {
	t.Helper()
	im := openFixture(t, name)
	s := mustSpace(t, im, im.Size)
	if s.meta == nil || len(s.meta.main) == 0 || s.meta.mirrorOnly {
		t.Fatalf("meta %+v, want a Metadata File", s.meta)
	}
	m := s.vol.lvd.Maps[s.meta.ref].Metadata
	n, err := s.sectorOf(s.meta.physRef, m.File)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, sectorSize)
	if _, err := im.ReadAt(b, int64(n)*sectorSize); err != nil {
		t.Fatal(err)
	}
	return binary.LittleEndian.Uint16(b)
}

func TestSpace_MetadataFileAsFE(t *testing.T) {
	if id := metadataFileTag(t, "bd250_winiso"); id != desc.TagFE {
		t.Errorf("winiso Metadata File tag %d, want %d (File Entry)", id, desc.TagFE)
	}
}

func TestSpace_MetadataFileAsEFE(t *testing.T) {
	if id := metadataFileTag(t, "bd250_imgburn"); id != desc.TagEFE {
		t.Errorf("ImgBurn Metadata File tag %d, want %d (Extended File Entry)", id, desc.TagEFE)
	}
}

func TestSpace_MetadataTagLocationIsMetadataBlock(t *testing.T) {
	im, lay := buildImage(t, metaSpec(false))
	s := mustSpace(t, im, im.Size())
	if _, err := readFSD(s, 1, lay.FSDBlock); err != nil {
		t.Fatalf("FSD with the metadata block as tag location: %v", err)
	}
	n := lay.PartitionSector(1, lay.FSDBlock)
	phys := uint32(n - uint64(lay.PartitionStart))
	if phys == lay.FSDBlock {
		t.Fatal("physical and metadata block coincide")
	}
	putU32(im, n, 12, phys)
	im.Retag(n, 0)
	s = mustSpace(t, im, im.Size())
	_, err := readFSD(s, 1, lay.FSDBlock)
	ce := wantCorrupt(t, err)
	if ce.Section != "ECMA-167 4/7.2.8" || ce.Offset != int64(n)*sectorSize {
		t.Errorf("section %q offset %d, want ECMA-167 4/7.2.8 at %d", ce.Section, ce.Offset, n*sectorSize)
	}
}

func TestSpace_MirrorEntryFallback(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	im.SetSector(uint64(lay.PartitionStart+lay.MetadataFile), nil)
	s := mustSpace(t, im, im.Size())
	if !s.meta.mirrorOnly {
		t.Fatal("mirrorOnly not set")
	}
	n, err := s.sectorOf(1, lay.FSDBlock)
	if want := mirrorSector(lay, lay.FSDBlock); err != nil || n != want {
		t.Errorf("sectorOf(FSD) = %d, %v, want the mirror sector %d", n, err, want)
	}
	if _, err := readFSD(s, 1, lay.FSDBlock); err != nil {
		t.Errorf("FSD: %v", err)
	}
	for path, e := range lay.Entries {
		if e.Partition != 1 {
			continue
		}
		if _, err := s.readDescriptor(1, e.Block, "File Entry", "ECMA-167 4/14.9", checkEntry); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// checkEntry is a readDescriptor check for a File Entry or an Extended File
// Entry.
func checkEntry(blk []byte, loc uint32) error {
	_, err := desc.ParseEntry(blk, loc)
	return err
}

func TestSpace_MirrorBlockFallback(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	main := lay.PartitionSector(1, lay.FSDBlock)
	mirror := mirrorSector(lay, lay.FSDBlock)
	if main == mirror {
		t.Fatal("duplicate metadata shares the FSD sector")
	}
	want := im.Sector(mirror)
	damage(im, main)
	s := mustSpace(t, im, im.Size())
	if s.meta.mirrorOnly {
		t.Fatal("mirrorOnly set with a valid Metadata File entry")
	}
	blk, err := readFSD(s, 1, lay.FSDBlock)
	if err != nil {
		t.Fatalf("FSD through the mirror: %v", err)
	}
	if !bytes.Equal(blk, want) {
		t.Error("block is not the mirror copy")
	}
	// A block without damage is read from the Metadata File.
	root := lay.Entries["."]
	im.Patch(mirrorSector(lay, root.Block), 100, []byte{0xAA})
	if _, err := s.readDescriptor(1, root.Block, "File Entry", "ECMA-167 4/14.9", checkEntry); err != nil {
		t.Errorf("root entry: %v", err)
	}
}

func TestSpace_SharedAllocation(t *testing.T) {
	im, lay := buildImage(t, metaSpec(false))
	im.SetSector(uint64(lay.PartitionStart+lay.MetadataFile), nil)
	s := mustSpace(t, im, im.Size())
	if !s.meta.mirrorOnly || s.meta.duplicate {
		t.Fatalf("mirrorOnly %v duplicate %v, want true false", s.meta.mirrorOnly, s.meta.duplicate)
	}
	main := lay.PartitionSector(1, lay.FSDBlock)
	if n, err := s.sectorOf(1, lay.FSDBlock); err != nil || n != main {
		t.Errorf("sectorOf(FSD) = %d, %v, want the shared sector %d", n, err, main)
	}
	if _, err := readFSD(s, 1, lay.FSDBlock); err != nil {
		t.Fatalf("FSD: %v", err)
	}
	damage(im, main)
	s = mustSpace(t, im, im.Size()) // the block cache holds the FSD as it was
	_, err := readFSD(s, 1, lay.FSDBlock)
	ce := wantCorrupt(t, err)
	if ce.Section != "ECMA-167 4/7.2.6" || ce.Offset != int64(main)*sectorSize {
		t.Errorf("section %q offset %d, want ECMA-167 4/7.2.6 at %d", ce.Section, ce.Offset, main*sectorSize)
	}

	// With both entries valid and the flag clear, a damaged block is not
	// retried: the mirror maps to the same sector.
	im, lay = buildImage(t, metaSpec(false))
	damage(im, lay.PartitionSector(1, lay.FSDBlock))
	s = mustSpace(t, im, im.Size())
	_, err = readFSD(s, 1, lay.FSDBlock)
	if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/7.2.6" {
		t.Errorf("section %q, want ECMA-167 4/7.2.6", ce.Section)
	}
}

func TestSpace_BothDamaged(t *testing.T) {
	t.Run("block", func(t *testing.T) {
		im, lay := buildImage(t, metaSpec(true))
		main := lay.PartitionSector(1, lay.FSDBlock)
		damage(im, main)
		damage(im, mirrorSector(lay, lay.FSDBlock))
		s := mustSpace(t, im, im.Size())
		_, err := readFSD(s, 1, lay.FSDBlock)
		ce := wantCorrupt(t, err)
		if ce.Section != "UDF 2.50 2.2.13" || ce.Offset != int64(main)*sectorSize || ce.Structure != "File Set Descriptor" {
			t.Errorf("%+v, want File Set Descriptor, UDF 2.50 2.2.13 at %d", ce, main*sectorSize)
		}
		var inner *CorruptError
		if !errors.As(ce.Err, &inner) || inner.Section != "ECMA-167 4/7.2.6" {
			t.Errorf("cause %v, want the CRC failure", ce.Err)
		}
	})
	t.Run("entries", func(t *testing.T) {
		im, lay := buildImage(t, metaSpec(true))
		im.SetSector(uint64(lay.PartitionStart+lay.MetadataFile), nil)
		im.SetSector(uint64(lay.PartitionStart+lay.MirrorFile), nil)
		_, err := openSpace(t, im, im.Size())
		if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.2.13" {
			t.Errorf("section %q, want UDF 2.50 2.2.13", ce.Section)
		}
	})
	t.Run("mirrorOnly", func(t *testing.T) {
		im, lay := buildImage(t, metaSpec(true))
		im.SetSector(uint64(lay.PartitionStart+lay.MetadataFile), nil)
		damage(im, mirrorSector(lay, lay.FSDBlock))
		s := mustSpace(t, im, im.Size())
		_, err := readFSD(s, 1, lay.FSDBlock)
		if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/7.2.6" {
			t.Errorf("section %q, want ECMA-167 4/7.2.6", ce.Section)
		}
	})
}

func TestSpace_OutOfRange(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	s := mustSpace(t, im, im.Size())
	length := lay.PartitionLength
	start := int64(lay.PartitionStart) * sectorSize

	if n, err := s.sectorOf(0, length-1); err != nil || n != uint64(lay.PartitionStart+length-1) {
		t.Errorf("sectorOf(0, last) = %d, %v", n, err)
	}
	if off, err := s.physicalRange(0, length-1, sectorSize); err != nil || off != start+int64(length-1)*sectorSize {
		t.Errorf("physicalRange(0, last, 2048) = %d, %v", off, err)
	}
	if off, err := s.physicalRange(0, length, 0); err != nil || off != start+int64(length)*sectorSize {
		t.Errorf("physicalRange(0, length, 0) = %d, %v", off, err)
	}
	if _, err := s.readBlocks(0, length-2, 2); err != nil {
		t.Errorf("readBlocks(0, last two): %v", err)
	}
	last := lay.MetadataBlocks - 1
	if _, err := s.sectorOf(1, last); err != nil {
		t.Errorf("sectorOf(1, last) = %v", err)
	}
	if _, err := s.readBlocks(1, 0, int(lay.MetadataBlocks)); err != nil {
		t.Errorf("readBlocks(whole metadata file): %v", err)
	}

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"sectorOf physical", second(s.sectorOf(0, length))},
		{"sectorOf physical max", second(s.sectorOf(0, 0xFFFFFFFF))},
		{"physicalRange", second(s.physicalRange(0, length-1, sectorSize+1))},
		{"physicalRange start", second(s.physicalRange(0, length+1, 0))},
		{"physicalRange huge", second(s.physicalRange(0, 0, 1<<62))},
		{"physicalRange negative", second(s.physicalRange(0, 0, -1))},
		{"physicalRange metadata", second(s.physicalRange(1, 0, sectorSize))},
		{"readBlocks physical", second(s.readBlocks(0, length-1, 2))},
		{"readBlocks negative", second(s.readBlocks(0, 0, -1))},
		{"sectorOf metadata", second(s.sectorOf(1, lay.MetadataBlocks))},
		{"sectorOfMirror metadata", second(s.sectorOfMirror(1, lay.MetadataBlocks))},
		{"sectorOfMirror physical", second(s.sectorOfMirror(0, 0))},
		{"readBlocks metadata", second(s.readBlocks(1, last, 2))},
		{"readDescriptor metadata", second(readFSD(s, 1, lay.MetadataBlocks))},
		{"readDescriptor physical", second(readFSD(s, 0, length))},
		{"unknown reference", second(s.sectorOf(2, 0))},
		{"unknown reference read", second(s.readBlocks(2, 0, 1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ce := wantCorrupt(t, tc.err)
			if ce.Section == "" || ce.Reason == "" {
				t.Errorf("%+v lacks section or reason", ce)
			}
		})
	}
}

// second returns the error of a two-value call.
func second[T any](_ T, err error) error { return err }

func TestSpace_MetadataTypeNotAllocatedReadsZero(t *testing.T) {
	spec := metaSpec(true)
	spec.MetadataNotAllocated = 32
	im, lay := buildImage(t, spec)
	s := mustSpace(t, im, im.Size())
	var rec uint32
	for _, r := range lay.MetadataRuns {
		rec += r.Blocks
	}
	if lay.MetadataBlocks != rec+32 {
		t.Fatalf("metadata blocks %d, recorded %d", lay.MetadataBlocks, rec)
	}
	b, err := s.readBlocks(1, rec-1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b[sectorSize:], make([]byte, 2*sectorSize)) {
		t.Error("not allocated blocks do not read as zeros")
	}
	if want := im.Sector(lay.PartitionSector(1, rec-1)); !bytes.Equal(b[:sectorSize], want) {
		t.Error("last recorded block differs")
	}
	_, err = readFSD(s, 1, rec)
	wantCorrupt(t, err)
	_, err = s.sectorOf(1, rec)
	wantCorrupt(t, err)
}

func TestSpace_MultiExtentMetadataFile(t *testing.T) {
	var kids []udftest.Node
	for i := range 100 {
		kids = append(kids, udftest.File{Name: "f" + strconv.Itoa(i)})
	}
	for _, dup := range []bool{false, true} {
		t.Run("duplicate="+strconv.FormatBool(dup), func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{
				Metadata: true, DuplicateMetadata: dup, MetadataExtents: 3,
				Root: udftest.Dir{Children: kids},
			})
			if len(lay.MetadataRuns) < 2 {
				t.Fatalf("runs %+v, want several", lay.MetadataRuns)
			}
			s := mustSpace(t, im, im.Size())
			if len(s.meta.main) != len(lay.MetadataRuns) {
				t.Errorf("%d runs, want %d", len(s.meta.main), len(lay.MetadataRuns))
			}
			for m := range lay.MetadataBlocks {
				n, err := s.sectorOf(1, m)
				if err != nil || n != lay.PartitionSector(1, m) {
					t.Fatalf("sectorOf(1, %d) = %d, %v, want %d", m, n, err, lay.PartitionSector(1, m))
				}
				n, err = s.sectorOfMirror(1, m)
				if err != nil || n != mirrorSector(lay, m) {
					t.Fatalf("sectorOfMirror(1, %d) = %d, %v, want %d", m, n, err, mirrorSector(lay, m))
				}
			}
			all, err := s.readBlocks(1, 0, int(lay.MetadataBlocks))
			if err != nil {
				t.Fatal(err)
			}
			for m := range lay.MetadataBlocks {
				got := all[int(m)*sectorSize : int(m+1)*sectorSize]
				if !bytes.Equal(got, im.Sector(lay.PartitionSector(1, m))) {
					t.Fatalf("readBlocks: block %d differs", m)
				}
			}
			for path, e := range lay.Entries {
				if _, err := s.readDescriptor(1, e.Block, "File Entry", "ECMA-167 4/14.9", checkEntry); err != nil {
					t.Errorf("%s: %v", path, err)
				}
			}
		})
	}
}

// metaEntryAD returns the byte offset of the first allocation descriptor in
// the Metadata File entry at sector n.
func metaEntryAD(im *udftest.Image, n uint64) int {
	b := im.Sector(n)
	if binary.LittleEndian.Uint16(b) == desc.TagEFE {
		return 216 + int(binary.LittleEndian.Uint32(b[208:]))
	}
	return 176 + int(binary.LittleEndian.Uint32(b[168:]))
}

func TestSpace_MetadataAEDRejected(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	n := uint64(lay.PartitionStart + lay.MetadataFile)
	ad := metaEntryAD(im, n)
	b := im.Sector(n)
	im.Patch(n, ad+3, []byte{b[ad+3] | 0xC0}) // type 3 (4/14.14.1.1)
	im.Retag(n, 0)

	v, err := openVolume(t, im, im.Size())
	if err != nil {
		t.Fatal(err)
	}
	m := v.lvd.Maps[1].Metadata
	_, err = loadMetadataFile(v, pmap{kind: pmapPhysical, start: lay.PartitionStart, length: lay.PartitionLength}, m.File, fileTypeMetadata)
	if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.2.13.1" || !strings.Contains(ce.Reason, "has type 3") {
		t.Errorf("section %q reason %q, want UDF 2.50 2.2.13.1 naming type 3", ce.Section, ce.Reason)
	}
	s, err := newSpace(v)
	if err != nil {
		t.Fatal(err)
	}
	if !s.meta.mirrorOnly {
		t.Error("rejected Metadata File did not fall back to the mirror")
	}
}

func TestSpace_MetadataFileRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		section string
		patch   func(im *udftest.Image, n uint64, ad int)
	}{
		{"file type", "UDF 2.50 2.2.13.1", func(im *udftest.Image, n uint64, _ int) {
			im.Patch(n, 16+11, []byte{5})
		}},
		{"long_ad form", "UDF 2.50 2.2.13.1", func(im *udftest.Image, n uint64, _ int) {
			b := im.Sector(n)
			im.Patch(n, 16+18, []byte{b[16+18]&^7 | 1})
		}},
		{"allocated not recorded", "UDF 2.50 2.2.13.1", func(im *udftest.Image, n uint64, ad int) {
			b := im.Sector(n)
			im.Patch(n, ad+3, []byte{b[ad+3]&0x3F | 0x40})
		}},
		{"information length", "UDF 2.50 2.2.13.1", func(im *udftest.Image, n uint64, _ int) {
			b := im.Sector(n)
			putU32(im, n, 56, binary.LittleEndian.Uint32(b[56:])+sectorSize)
		}},
		{"partial block", "UDF 2.50 2.2.13.1", func(im *udftest.Image, n uint64, ad int) {
			b := im.Sector(n)
			im.Patch(n, ad, []byte{b[ad] | 1})
			putU32(im, n, 56, binary.LittleEndian.Uint32(b[56:])+1)
		}},
		{"extent outside the partition", "ECMA-167 3/8.8.1", func(im *udftest.Image, n uint64, ad int) {
			putU32(im, n, ad+4, 0xFFFFFF00)
		}},
		{"tag location", "ECMA-167 4/7.2.8", func(im *udftest.Image, n uint64, _ int) {
			putU32(im, n, 12, uint32(n))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			im, lay := buildImage(t, metaSpec(true))
			n := uint64(lay.PartitionStart + lay.MetadataFile)
			tc.patch(im, n, metaEntryAD(im, n))
			im.Retag(n, 0)
			v, err := openVolume(t, im, im.Size())
			if err != nil {
				t.Fatal(err)
			}
			_, err = loadMetadataFile(v, pmap{kind: pmapPhysical, start: lay.PartitionStart, length: lay.PartitionLength}, lay.MetadataFile, fileTypeMetadata)
			ce := wantCorrupt(t, err)
			if ce.Section != tc.section {
				t.Errorf("section %q, want %q (%v)", ce.Section, tc.section, err)
			}
			if ce.Offset != int64(n)*sectorSize {
				t.Errorf("offset %d, want %d", ce.Offset, n*sectorSize)
			}
		})
	}
	t.Run("mirror file type", func(t *testing.T) {
		im, lay := buildImage(t, metaSpec(true))
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		phys := pmap{kind: pmapPhysical, start: lay.PartitionStart, length: lay.PartitionLength}
		_, err = loadMetadataFile(v, phys, lay.MirrorFile, fileTypeMetadata)
		wantCorrupt(t, err)
		if _, err := loadMetadataFile(v, phys, lay.MirrorFile, fileTypeMirror); err != nil {
			t.Error(err)
		}
	})
}

func TestSpace_MetadataMapRules(t *testing.T) {
	t.Run("no type 1 map for the partition", func(t *testing.T) {
		im, _ := buildImage(t, metaSpec(true))
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		v.pds[7] = v.pds[0]
		m := v.lvd.Maps[1]
		m.Number = 7
		v.lvd.Maps = []desc.PartitionMap{v.lvd.Maps[0], m}
		_, err = newSpace(v)
		if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.2.10" {
			t.Errorf("section %q, want UDF 2.50 2.2.10", ce.Section)
		}
	})
	t.Run("second metadata map", func(t *testing.T) {
		im, _ := buildImage(t, metaSpec(true))
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		v.lvd.Maps = append(v.lvd.Maps, v.lvd.Maps[1])
		_, err = newSpace(v)
		if ce := wantCorrupt(t, err); ce.Section != "UDF 2.50 2.2.10" {
			t.Errorf("section %q, want UDF 2.50 2.2.10", ce.Section)
		}
	})
}

// type2Map is the body of a Type 2 partition map (after type and length)
// with the given Partition Type Identifier, volume 1, partition 0.
func type2Map(id string) []byte {
	body := make([]byte, 62)
	copy(body[2:], udftest.EntityID(id, udftest.UDFSuffix(0x0250)))
	body[34] = 1
	return body
}

// unsupportedMap opens a volume with an extra map and checks the error.
func unsupportedMap(t *testing.T, m udftest.RawMap, feature, section string) {
	t.Helper()
	spec := metaSpec(true)
	spec.ExtraMaps = []udftest.RawMap{m}
	im, _ := buildImage(t, spec)
	_, err := openSpace(t, im, im.Size())
	if ue := wantUnsupported(t, err, feature); ue.Section != section {
		t.Errorf("section %q, want %q", ue.Section, section)
	}
}

func TestSpace_VirtualUnsupported(t *testing.T) {
	unsupportedMap(t, udftest.RawMap{Type: 2, Body: type2Map("*UDF Virtual Partition")}, "virtual partition", "UDF 2.50 2.2.8")
}

func TestSpace_SparableUnsupported(t *testing.T) {
	unsupportedMap(t, udftest.RawMap{Type: 2, Body: type2Map("*UDF Sparable Partition")}, "sparable partition", "UDF 2.50 2.2.9")
}

func TestSpace_UnknownType2Unsupported(t *testing.T) {
	unsupportedMap(t, udftest.RawMap{Type: 2, Body: type2Map("*Other Partition")}, "Type 2 partition map", "ECMA-167 3/10.7.3")
}

func TestSpace_OtherMapTypeUnsupported(t *testing.T) {
	for _, typ := range []uint8{0, 3, 255} {
		t.Run(strconv.Itoa(int(typ)), func(t *testing.T) {
			unsupportedMap(t, udftest.RawMap{Type: typ, Body: make([]byte, 4)}, "partition map type", "ECMA-167 3/10.7.1.1")
		})
	}
}

// A reader error while loading the Metadata File is returned, not treated
// as damage that the mirror repairs.
func TestSpace_ReaderErrorNotCorrupt(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	v, err := openVolume(t, im, im.Size())
	if err != nil {
		t.Fatal(err)
	}
	bad := uint64(lay.PartitionStart + lay.MetadataFile)
	v.rd = testReader(t, failAt{im, int64(bad) * sectorSize}, im.Size())
	_, err = newSpace(v)
	if err == nil || errors.Is(err, ErrCorrupt) || !errors.Is(err, errBoom) {
		t.Errorf("error %v, want the reader error", err)
	}
	var ce *udferr.CorruptError
	if errors.As(err, &ce) {
		t.Errorf("reader error reported as %v", ce)
	}
}

var errBoom = errors.New("boom")

// failAt fails reads that touch byte off.
type failAt struct {
	r interface {
		ReadAt(p []byte, off int64) (int, error)
	}
	off int64
}

func (f failAt) ReadAt(p []byte, off int64) (int, error) {
	if off <= f.off && f.off < off+int64(len(p)) {
		return 0, errBoom
	}
	return f.r.ReadAt(p, off)
}

func TestSpace_MetadataExtentAtPartitionEnd(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra uint32
		ok    bool
	}{{"ends at the partition end", 0, true}, {"one block beyond", 1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			im, lay := buildImage(t, metaSpec(true))
			n := uint64(lay.PartitionStart + lay.MetadataFile)
			ad := metaEntryAD(im, n)
			putU32(im, n, ad+4, lay.PartitionLength-lay.MetadataRuns[0].Blocks+tc.extra)
			im.Retag(n, 0)
			v, err := openVolume(t, im, im.Size())
			if err != nil {
				t.Fatal(err)
			}
			phys := pmap{kind: pmapPhysical, start: lay.PartitionStart, length: lay.PartitionLength}
			runs, err := loadMetadataFile(v, phys, lay.MetadataFile, fileTypeMetadata)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				if want := uint64(lay.PartitionStart + lay.PartitionLength - lay.MetadataRuns[0].Blocks); runs[0].sector != want {
					t.Errorf("first run at sector %d, want %d", runs[0].sector, want)
				}
				return
			}
			if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 3/8.8.1" {
				t.Errorf("section %q, want ECMA-167 3/8.8.1", ce.Section)
			}
		})
	}
}

func TestSpace_MetadataEntryBeyondPartition(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	v, err := openVolume(t, im, im.Size())
	if err != nil {
		t.Fatal(err)
	}
	phys := pmap{kind: pmapPhysical, start: lay.PartitionStart, length: lay.PartitionLength}
	_, err = loadMetadataFile(v, phys, lay.PartitionLength, fileTypeMirror)
	if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 3/8.8.1" {
		t.Errorf("section %q, want ECMA-167 3/8.8.1", ce.Section)
	}
	if _, err := loadMetadataFile(v, phys, lay.PartitionLength-1, fileTypeMirror); err != nil {
		t.Errorf("mirror entry at the last block: %v", err)
	}
}

func TestSpace_MirrorEntryDamaged(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	im.SetSector(uint64(lay.PartitionStart+lay.MirrorFile), nil)
	main := lay.PartitionSector(1, lay.FSDBlock)
	damage(im, main)
	s := mustSpace(t, im, im.Size())
	if s.meta.mirrorOnly || s.meta.mirror != nil || len(s.meta.main) == 0 {
		t.Fatalf("mirrorOnly %v mirror %v main %v, want the Metadata File only", s.meta.mirrorOnly, s.meta.mirror, s.meta.main)
	}
	_, err := readFSD(s, 1, lay.FSDBlock)
	ce := wantCorrupt(t, err)
	if ce.Section != "ECMA-167 4/7.2.6" || ce.Offset != int64(main)*sectorSize {
		t.Errorf("%v, want the CRC failure of the main copy", err)
	}
	_, err = s.sectorOfMirror(1, lay.FSDBlock)
	wantCorrupt(t, err)
	if _, err := s.readDescriptor(1, lay.Entries["."].Block, "File Entry", "ECMA-167 4/14.9", checkEntry); err != nil {
		t.Errorf("root entry: %v", err)
	}
}

// A block that cannot be located in the Metadata File is not retried
// through the mirror: the range error is returned unchanged.
func TestSpace_RangeErrorNotRetried(t *testing.T) {
	im, lay := buildImage(t, metaSpec(true))
	s := mustSpace(t, im, im.Size())
	_, err := readFSD(s, 1, lay.MetadataBlocks)
	ce := wantCorrupt(t, err)
	if ce.Err != nil || !strings.Contains(ce.Reason, "beyond the Metadata File") {
		t.Errorf("%v, want the unchanged range error", err)
	}
}

// An image cut inside the partition, after the structures, opens; blocks
// inside the image read, a block past the end fails with a CorruptError
// wrapping io.ErrUnexpectedEOF (design 6.2).
func TestSpace_TruncatedPartition(t *testing.T) {
	big := int64(64 * sectorSize)
	for _, meta := range []bool{false, true} {
		t.Run("metadata="+strconv.FormatBool(meta), func(t *testing.T) {
			spec := udftest.Spec{Revision: 0x0102, Root: udftest.Dir{Children: []udftest.Node{
				udftest.File{Name: "a", Data: []byte("early")},
				udftest.File{Name: "big", Size: big, Pattern: func(off int64) byte { return byte(off/sectorSize + 1) }},
			}}}
			if meta {
				spec = udftest.Spec{Metadata: true, DuplicateMetadata: true, Root: spec.Root}
			}
			im, lay := buildImage(t, spec)
			a, b := lay.Entries["a"], lay.Entries["big"]
			cut := b.DataSectors[0] + 8 // inside big, before the partition end
			if end := uint64(lay.PartitionStart + lay.PartitionLength); cut >= end || a.DataSectors[0] >= cut {
				t.Fatalf("cut %d, a at %d, partition end %d", cut, a.DataSectors[0], end)
			}
			s := mustSpace(t, im, int64(cut)*sectorSize)
			if !s.vol.truncated {
				t.Error("truncated not set")
			}
			if meta && s.meta.mirrorOnly {
				t.Error("Metadata File inside the image not used")
			}
			fsdRef := uint16(0)
			if meta {
				fsdRef = 1
			}
			if _, err := readFSD(s, fsdRef, lay.FSDBlock); err != nil {
				t.Errorf("FSD: %v", err)
			}
			blk := uint32(a.DataSectors[0] - uint64(lay.PartitionStart))
			got, err := s.readBlocks(0, blk, 1)
			if err != nil || string(got[:5]) != "early" {
				t.Errorf("early file: %q, %v", got[:min(len(got), 5)], err)
			}
			bb := uint32(b.DataSectors[0] - uint64(lay.PartitionStart))
			if _, err := s.readBlocks(0, bb, 8); err != nil {
				t.Errorf("big file blocks inside the image: %v", err)
			}
			if _, err := s.physicalRange(0, bb, big); err != nil {
				t.Errorf("physicalRange checks the partition, not the image: %v", err)
			}
			_, err = s.readBlocks(0, bb, 9)
			wantCorrupt(t, err)
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("error %v does not match io.ErrUnexpectedEOF", err)
			}
		})
	}
}
