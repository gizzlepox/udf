package udftest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The checks in this file decode bytes by hand from the field tables of
// ECMA-167 and UDF 2.50; they share no code with the builder except Image.

func u16(b []byte, off int) uint16 { return binary.LittleEndian.Uint16(b[off:]) }
func u32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }
func u64(b []byte, off int) uint64 { return binary.LittleEndian.Uint64(b[off:]) }

// bitCRC is CRC-ITU-T (x^16 + x^12 + x^5 + 1, initial 0, MSB first, no final
// XOR; ECMA-167 3/7.2.6) computed bit by bit, without a table.
func bitCRC(b []byte) uint16 {
	var c uint16
	for _, v := range b {
		for i := 7; i >= 0; i-- {
			in := uint16(v>>uint(i)) & 1
			top := c >> 15
			c <<= 1
			if top^in == 1 {
				c ^= 0x1021
			}
		}
	}
	return c
}

// tagSum is the Tag Checksum of ECMA-167 3/7.2.3: bytes 0 to 3 and 5 to 15
// summed modulo 256.
func tagSum(b []byte) uint8 {
	var s uint8
	for i := range 16 {
		if i != 4 {
			s += b[i]
		}
	}
	return s
}

// checkTag verifies the descriptor tag at b[0] (ECMA-167 3/7.2, 4/7.2) and
// returns its CRC length.
func checkTag(t *testing.T, what string, b []byte, id, version uint16, loc uint32) int {
	t.Helper()
	if got := u16(b, 0); got != id {
		t.Fatalf("%s: tag identifier %d, want %d", what, got, id)
	}
	if got := u16(b, 2); got != version {
		t.Errorf("%s: descriptor version %d, want %d", what, got, version)
	}
	if b[4] != tagSum(b) {
		t.Errorf("%s: tag checksum %#02x, want %#02x", what, b[4], tagSum(b))
	}
	if b[5] != 0 {
		t.Errorf("%s: reserved byte %#02x", what, b[5])
	}
	n := int(u16(b, 10))
	if 16+n > len(b) {
		t.Fatalf("%s: CRC length %d beyond %d bytes", what, n, len(b))
	}
	if got, want := u16(b, 8), bitCRC(b[16:16+n]); got != want {
		t.Errorf("%s: descriptor CRC %#04x, want %#04x", what, got, want)
	}
	if got := u32(b, 12); got != loc {
		t.Errorf("%s: tag location %d, want %d", what, got, loc)
	}
	return n
}

func mustBuild(t *testing.T, s Spec) (*Image, *Layout) {
	t.Helper()
	im, lay, err := Build(s)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return im, lay
}

func osta(rev uint16) []byte {
	// OSTA Domain Identifier Suffix (UDF 2.50 2.1.5.3): revision, flags 0.
	return []byte{byte(rev), byte(rev >> 8), 0, 0, 0, 0, 0, 0}
}

func TestBuild_Minimal102(t *testing.T) {
	im, lay := mustBuild(t, Spec{
		Revision: 0x0102,
		Root:     Dir{Children: []Node{File{Name: "A.TXT", Data: []byte("hello")}}},
	})

	// Volume Recognition Sequence (ECMA-167 2/9.2, 3/9.1, 2/9.3).
	for i, id := range []string{"BEA01", "NSR02", "TEA01"} {
		s := im.Sector(16 + uint64(i))
		if s[0] != 0 || string(s[1:6]) != id || s[6] != 1 {
			t.Errorf("sector %d: % x, want type 0 %q version 1", 16+i, s[:7], id)
		}
		if !bytes.Equal(s[7:], make([]byte, 2041)) {
			t.Errorf("sector %d: structure data not zero", 16+i)
		}
	}
	if s := im.Sector(19); !bytes.Equal(s, make([]byte, 2048)) {
		t.Errorf("sector 19 after TEA01 is not blank")
	}

	// Anchor Volume Descriptor Pointer (ECMA-167 3/10.2; UDF 2.50 2.2.3).
	last := uint64(im.Size()/2048) - 1
	for _, n := range []uint64{256, last} {
		b := im.Sector(n)
		if crcLen := checkTag(t, "AVDP", b, 2, 2, uint32(n)); crcLen != 496 {
			t.Errorf("AVDP at %d: CRC length %d, want 496", n, crcLen)
		}
		if u32(b, 16) != 16*2048 || u32(b, 20) != 32 {
			t.Errorf("AVDP at %d: main extent %d@%d, want 32768@32", n, u32(b, 16), u32(b, 20))
		}
		if u32(b, 24) != 16*2048 || u32(b, 28) != 48 {
			t.Errorf("AVDP at %d: reserve extent %d@%d, want 32768@48", n, u32(b, 24), u32(b, 28))
		}
		if !bytes.Equal(b[32:], make([]byte, 2048-32)) {
			t.Errorf("AVDP at %d: reserved bytes not zero", n)
		}
	}
	if len(lay.Anchors) != 2 || lay.Anchors[0] != 256 || lay.Anchors[1] != last {
		t.Errorf("Layout.Anchors = %v, want [256 %d]", lay.Anchors, last)
	}

	// Partition Descriptor (ECMA-167 3/10.5): contents "+NSR02", start 288.
	pd := im.Sector(lay.MainVDS.PD)
	checkTag(t, "PD", pd, 5, 2, uint32(lay.MainVDS.PD))
	if string(pd[25:31]) != "+NSR02" || u32(pd, 188) != 288 || u32(pd, 192) != lay.PartitionLength {
		t.Errorf("PD: contents %q start %d length %d", pd[25:31], u32(pd, 188), u32(pd, 192))
	}
	if lay.PartitionStart != 288 || uint64(lay.PartitionStart)+uint64(lay.PartitionLength) > last {
		t.Errorf("partition %d+%d, anchor N %d", lay.PartitionStart, lay.PartitionLength, last)
	}

	// Logical Volume Descriptor: domain revision 1.02, one Type 1 map.
	lvd := im.Sector(lay.MainVDS.LVD)
	checkTag(t, "LVD", lvd, 6, 2, uint32(lay.MainVDS.LVD))
	if u32(lvd, 212) != 2048 {
		t.Errorf("LVD block size %d", u32(lvd, 212))
	}
	if string(lvd[217:236]) != "*OSTA UDF Compliant" || !bytes.Equal(lvd[240:248], osta(0x0102)) {
		t.Errorf("LVD domain %q suffix % x", lvd[217:240], lvd[240:248])
	}
	if u32(lvd, 264) != 6 || u32(lvd, 268) != 1 || !bytes.Equal(lvd[440:446], []byte{1, 6, 1, 0, 0, 0}) {
		t.Errorf("LVD maps: MT_L %d N_PM %d map % x", u32(lvd, 264), u32(lvd, 268), lvd[440:446])
	}
	// File Set Descriptor long_ad in Logical Volume Contents Use (4/3.1).
	if u32(lvd, 248+4) != 0 || u16(lvd, 248+8) != 0 {
		t.Errorf("LVD file set at %d ref %d", u32(lvd, 252), u16(lvd, 256))
	}

	// File Set Descriptor at partition block 0, tag location 0 (4/7.2.8).
	fsd := im.Sector(uint64(lay.PartitionStart))
	checkTag(t, "FSD", fsd, 256, 2, 0)
	root := lay.Entries["."]
	if u32(fsd, 400+4) != root.Block || u16(fsd, 400+8) != 0 {
		t.Errorf("FSD root ICB %d ref %d, want %d ref 0", u32(fsd, 404), u16(fsd, 408), root.Block)
	}
	checkTag(t, "TD after FSD", im.Sector(uint64(lay.PartitionStart)+1), 8, 2, 1)

	// The file's entry and its data.
	a := lay.Entries["A.TXT"]
	fe := im.Sector(a.Sector)
	checkTag(t, "FE", fe, 261, 2, a.Block)
	if fe[16+11] != 5 || u16(fe, 16+18)&7 != 0 || u64(fe, 56) != 5 {
		t.Errorf("FE: type %d form %d size %d", fe[27], u16(fe, 34)&7, u64(fe, 56))
	}
	if len(a.DataSectors) != 1 || !bytes.Equal(im.Sector(a.DataSectors[0])[:5], []byte("hello")) {
		t.Errorf("data sectors %v", a.DataSectors)
	}
}

func TestBuild_Minimal250Metadata(t *testing.T) {
	im, lay := mustBuild(t, Spec{
		Metadata:          true,
		DuplicateMetadata: true,
		Root:              Dir{Children: []Node{File{Name: "a", Data: []byte("x")}}},
	})
	for i, id := range []string{"BEA01", "NSR03", "TEA01"} {
		if s := im.Sector(16 + uint64(i)); string(s[1:6]) != id {
			t.Errorf("sector %d: %q, want %q", 16+i, s[1:6], id)
		}
	}
	lvd := im.Sector(lay.MainVDS.LVD)
	checkTag(t, "LVD", lvd, 6, 3, uint32(lay.MainVDS.LVD))
	if !bytes.Equal(lvd[240:248], osta(0x0250)) {
		t.Errorf("LVD domain suffix % x", lvd[240:248])
	}
	if u32(lvd, 264) != 70 || u32(lvd, 268) != 2 {
		t.Fatalf("LVD MT_L %d N_PM %d, want 70 2", u32(lvd, 264), u32(lvd, 268))
	}
	if !bytes.Equal(lvd[440:446], []byte{1, 6, 1, 0, 0, 0}) {
		t.Errorf("type 1 map % x", lvd[440:446])
	}
	// Metadata Partition Map, UDF 2.50 2.2.10 layout.
	m := lvd[446 : 446+64]
	if m[0] != 2 || m[1] != 64 || m[2] != 0 || m[3] != 0 {
		t.Errorf("map header % x", m[:4])
	}
	if m[4] != 0 || string(m[5:28]) != "*UDF Metadata Partition" {
		t.Errorf("partition type identifier %q", m[4:28])
	}
	if u16(m, 28) != 0x0250 || !bytes.Equal(m[32:36], make([]byte, 4)) {
		t.Errorf("UDF identifier suffix % x", m[28:36])
	}
	if u16(m, 36) != 1 || u16(m, 38) != 0 {
		t.Errorf("volume sequence %d partition %d", u16(m, 36), u16(m, 38))
	}
	if u32(m, 40) != lay.MetadataFile || u32(m, 44) != lay.MirrorFile || u32(m, 48) != 0xFFFFFFFF {
		t.Errorf("file %d mirror %d bitmap %#x", u32(m, 40), u32(m, 44), u32(m, 48))
	}
	if u32(m, 52) != 32 || u16(m, 56) != 32 || m[58] != 1 || !bytes.Equal(m[59:64], make([]byte, 5)) {
		t.Errorf("units %d/%d flags %d reserved % x", u32(m, 52), u16(m, 56), m[58], m[59:])
	}
	// The LVD's file set long_ad names metadata block 0, reference 1.
	if u32(lvd, 252) != 0 || u16(lvd, 256) != 1 {
		t.Errorf("LVD file set at %d ref %d", u32(lvd, 252), u16(lvd, 256))
	}

	// Metadata File and Mirror File entries (UDF 2.50 2.2.13.1).
	start := uint64(lay.PartitionStart)
	for _, c := range []struct {
		what  string
		block uint32
		typ   uint8
		ext   uint32
	}{
		{"metadata file", lay.MetadataFile, 250, lay.MetadataExtentStart},
		{"mirror file", lay.MirrorFile, 251, lay.MirrorExtentStart},
	} {
		b := im.Sector(start + uint64(c.block))
		checkTag(t, c.what, b, 266, 3, c.block)
		if b[16+11] != c.typ || u16(b, 16+18)&7 != 0 {
			t.Errorf("%s: file type %d form %d", c.what, b[27], u16(b, 34)&7)
		}
		lea, lad := u32(b, 208), u32(b, 212)
		if lad != 8 || u64(b, 56) != uint64(lay.MetadataBlocks)*2048 || u64(b, 200) != 0 || u16(b, 48) != 0 {
			t.Errorf("%s: L_AD %d size %d unique %d links %d", c.what, lad, u64(b, 56), u64(b, 200), u16(b, 48))
		}
		ad := b[216+lea:]
		if u32(ad, 0) != lay.MetadataBlocks*2048 || u32(ad, 4) != c.ext {
			t.Errorf("%s: short_ad %#x@%d, want %d@%d", c.what, u32(ad, 0), u32(ad, 4), lay.MetadataBlocks*2048, c.ext)
		}
		if c.ext%32 != 0 || lay.MetadataBlocks%32 != 0 {
			t.Errorf("%s: extent %d+%d not aligned to 32", c.what, c.ext, lay.MetadataBlocks)
		}
	}
	if lay.MetadataFile != 0 || lay.MirrorFile != lay.PartitionLength-1 {
		t.Errorf("metadata file at %d, mirror at %d of %d", lay.MetadataFile, lay.MirrorFile, lay.PartitionLength)
	}
	// Reserve VDS after the partition, then the anchor at N (as on BDs).
	end := uint64(lay.PartitionStart) + uint64(lay.PartitionLength)
	last := uint64(im.Size()/2048) - 1
	if lay.ReserveVDS.PVD != end || last != end+16 {
		t.Errorf("reserve VDS at %d, N %d, partition end %d", lay.ReserveVDS.PVD, last, end)
	}
	checkTag(t, "reserve PVD", im.Sector(end), 1, 3, uint32(end))
	if avdp := im.Sector(last); u32(avdp, 24) != 16*2048 || uint64(u32(avdp, 28)) != end {
		t.Errorf("AVDP reserve extent %d@%d, want 32768@%d", u32(avdp, 24), u32(avdp, 28), end)
	}

	// FSD at metadata block 0 carries tag location 0 in both copies.
	main := im.Sector(start + uint64(lay.MetadataExtentStart))
	mirror := im.Sector(start + uint64(lay.MirrorExtentStart))
	checkTag(t, "FSD", main, 256, 3, 0)
	if !bytes.Equal(main, mirror) {
		t.Errorf("mirror copy of metadata block 0 differs")
	}
	a := lay.Entries["a"]
	if a.Partition != 1 || lay.Entries["."].Partition != 1 {
		t.Errorf("entries in partition %d and %d, want 1", a.Partition, lay.Entries["."].Partition)
	}
	fe := im.Sector(a.Sector)
	checkTag(t, "file entry", fe, 261, 3, a.Block)
	if u16(fe, 34)&7 != 1 {
		t.Errorf("file in a metadata volume uses form %d, want long_ad", u16(fe, 34)&7)
	}
	ad := fe[176+u32(fe, 168):]
	if u16(ad, 8) != 0 || u32(ad, 0) != 1 {
		t.Errorf("file long_ad ref %d length %d, want ref 0 length 1", u16(ad, 8), u32(ad, 0))
	}
	if got := start + uint64(u32(ad, 4)); got != a.DataSectors[0] || im.Sector(got)[0] != 'x' {
		t.Errorf("file data at %d, layout says %v", got, a.DataSectors)
	}
}

func TestBuild_LayoutEntries(t *testing.T) {
	big := File{Name: "big", Size: 7*2048 + 5, Pattern: func(off int64) byte { return byte(off*7 + off>>11) }, ExtentBytes: 2 * 2048}
	spec := Spec{
		Revision: 0x0250, Metadata: true,
		Root: Dir{Children: []Node{
			Dir{Name: "d1", Children: []Node{
				Dir{Name: "d2", Children: []Node{File{Name: "leaf", Data: []byte("leaf data")}}},
				big,
				File{Name: "aed", Data: bytes.Repeat([]byte{9}, 5*2048), ExtentBytes: 2048, AEDEvery: 2},
				File{Name: "emb", Data: []byte("embedded"), Form: FormEmbedded, Extended: true},
			}},
			Symlink{Name: "ln", Components: []PathComponent{{Type: 5, Name: "d1"}}},
		}},
	}
	im, lay := mustBuild(t, spec)
	want := []string{".", "d1", "d1/d2", "d1/d2/leaf", "d1/big", "d1/aed", "d1/emb", "ln"}
	if len(lay.Entries) != len(want) {
		t.Errorf("%d entries, want %d: %v", len(lay.Entries), len(want), lay.Entries)
	}
	for _, p := range want {
		e, ok := lay.Entries[p]
		if !ok {
			t.Fatalf("no entry for %q", p)
		}
		id := uint16(261)
		if p == "d1/emb" {
			id = 266
		}
		b := im.Sector(e.Sector)
		checkTag(t, p, b, id, 3, e.Block)
		if wantSec := uint64(lay.PartitionStart) + uint64(lay.MetadataExtentStart) + uint64(e.Block); e.Sector != wantSec || e.Partition != 1 {
			t.Errorf("%s: sector %d ref %d, want %d ref 1", p, e.Sector, e.Partition, wantSec)
		}
	}

	// big: four long_ads of 2, 2, 2 and 1 blocks; the bytes at each data
	// sector are the pattern at that file offset.
	e := lay.Entries["d1/big"]
	if len(e.DataSectors) != 4 {
		t.Fatalf("big: %d data sectors, want 4", len(e.DataSectors))
	}
	fe := im.Sector(e.Sector)
	if u32(fe, 172) != 4*16 || u64(fe, 56) != uint64(big.Size) {
		t.Errorf("big: L_AD %d size %d", u32(fe, 172), u64(fe, 56))
	}
	for i, s := range e.DataSectors {
		ad := fe[176+u32(fe, 168)+uint32(16*i):]
		wantLen := uint32(2 * 2048)
		if i == 3 {
			wantLen = 2048 + 5
		}
		if u32(ad, 0) != wantLen || uint64(lay.PartitionStart)+uint64(u32(ad, 4)) != s {
			t.Errorf("big ad %d: length %#x at %d, layout sector %d", i, u32(ad, 0), u32(ad, 4), s)
		}
		got := make([]byte, wantLen)
		if _, err := im.ReadAt(got, int64(s)*2048); err != nil {
			t.Fatal(err)
		}
		for j := range got {
			if off := int64(i)*2*2048 + int64(j); got[j] != big.Pattern(off) {
				t.Fatalf("big: byte %d is %d, want %d", off, got[j], big.Pattern(off))
			}
		}
	}

	// aed: entry holds 2 short... long_ads and a continuation; two AEDs.
	e = lay.Entries["d1/aed"]
	if len(e.AEDSectors) != 2 || len(e.DataSectors) != 5 {
		t.Fatalf("aed: %d AEDs %d data sectors, want 2 and 5", len(e.AEDSectors), len(e.DataSectors))
	}
	fe = im.Sector(e.Sector)
	ad := fe[176+u32(fe, 168):]
	if u32(fe, 172) != 3*16 || u32(ad, 32)>>30 != 3 {
		t.Errorf("aed: L_AD %d, third descriptor type %d", u32(fe, 172), u32(ad, 32)>>30)
	}
	for i, s := range e.AEDSectors {
		blk := uint32(s - uint64(lay.PartitionStart) - uint64(lay.MetadataExtentStart))
		b := im.Sector(s)
		n := checkTag(t, "AED", b, 258, 3, blk)
		if u32(b, 16) != 0 || n != 8+int(u32(b, 20)) {
			t.Errorf("AED %d: previous %d L_AD %d CRC length %d", i, u32(b, 16), u32(b, 20), n)
		}
	}
	if got := u32(im.Sector(e.AEDSectors[1]), 20); got != 16 {
		t.Errorf("last AED L_AD %d, want one long_ad", got)
	}

	// emb: Extended File Entry with the data in place of the descriptors.
	e = lay.Entries["d1/emb"]
	fe = im.Sector(e.Sector)
	if u16(fe, 34)&7 != 3 || u32(fe, 212) != 8 || string(fe[216+u32(fe, 208):][:8]) != "embedded" || len(e.DataSectors) != 0 {
		t.Errorf("emb: form %d L_AD %d data sectors %v", u16(fe, 34)&7, u32(fe, 212), e.DataSectors)
	}

	// ln: file type 12 whose data is a path component (ECMA-167 4/14.16.1).
	fe = im.Sector(lay.Entries["ln"].Sector)
	if fe[27] != 12 || u64(fe, 56) != 4+3 {
		t.Errorf("ln: type %d size %d", fe[27], u64(fe, 56))
	}
}

func TestBuild_Strategy4096(t *testing.T) {
	im, lay := mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: []Node{
		File{Name: "f", Data: []byte("current"), Strategy4096: 2},
	}}})
	e := lay.Entries["f"]
	if len(e.Chain) != 3 || e.Chain[0] != e.Sector {
		t.Fatalf("chain %v, entry sector %d", e.Chain, e.Sector)
	}
	for i, s := range e.Chain {
		blk := uint32(s - uint64(lay.PartitionStart))
		de := im.Sector(s)
		checkTag(t, "direct entry", de, 261, 2, blk)
		// icbtag (4/14.6): prior entries, strategy 4096, parameter 1, max 2.
		if u32(de, 16) != uint32(i) || u16(de, 20) != 4096 || u16(de, 22) != 1 || u16(de, 24) != 2 {
			t.Errorf("entry %d: icbtag % x", i, de[16:36])
		}
		size := uint64(0)
		if i == 2 {
			size = 7
		}
		if u64(de, 56) != size {
			t.Errorf("entry %d: size %d, want %d", i, u64(de, 56), size)
		}
		// Parent ICB Location (4/14.6.7): the ICB whose Indirect Entry
		// names this ICB, that is the previous one; none for the first.
		wantParent := uint32(0)
		if i > 0 {
			wantParent = uint32(e.Chain[i-1] - uint64(lay.PartitionStart))
		}
		if u32(de, 16+12) != wantParent {
			t.Errorf("entry %d: parent ICB %d, want %d", i, u32(de, 28), wantParent)
		}
		next := im.Sector(s + 1)
		if u32(next, 16+12) != wantParent || u16(next, 16+16) != 0 {
			t.Errorf("IE/TE %d: parent ICB %d ref %d, want %d", i, u32(next, 28), u16(next, 32), wantParent)
		}
		if i < 2 {
			checkTag(t, "indirect entry", next, 259, 2, blk+1)
			if next[16+11] != 3 || uint64(u32(next, 36+4)) != e.Chain[i+1]-uint64(lay.PartitionStart) {
				t.Errorf("IE %d: type %d target %d", i, next[27], u32(next, 40))
			}
		} else {
			checkTag(t, "terminal entry", next, 260, 2, blk+1)
			if next[16+11] != 11 {
				t.Errorf("TE file type %d", next[27])
			}
		}
	}
}

func TestBuild_Sparse(t *testing.T) {
	data := bytes.Repeat([]byte{0xAB}, 4*2048)
	im, lay := mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: []Node{
		File{Name: "s1", Data: data, Sparse: []Range{{2048, 2048}}, SparseType: 1, Form: FormExt},
		File{Name: "s2", Data: data, Sparse: []Range{{0, 2048}, {3 * 2048, 2048}}, SparseType: 2},
	}}})
	fe := im.Sector(lay.Entries["s1"].Sector)
	if u16(fe, 34)&7 != 2 || u32(fe, 172) != 3*20 {
		t.Fatalf("s1: form %d L_AD %d", u16(fe, 34)&7, u32(fe, 172))
	}
	ad := fe[176+u32(fe, 168):]
	for i, want := range []uint32{0, 1, 0} {
		x := ad[20*i:]
		if u32(x, 0)>>30 != want || u32(x, 0)&0x3FFFFFFF != []uint32{2048, 2048, 2 * 2048}[i] {
			t.Errorf("s1 ext_ad %d: length %#x", i, u32(x, 0))
		}
		if rec := u32(x, 4); (want == 0) != (rec == u32(x, 0)&0x3FFFFFFF) {
			t.Errorf("s1 ext_ad %d: recorded %d", i, rec)
		}
	}
	if s := lay.Entries["s1"].DataSectors; len(s) != 3 || s[1] == 0 || !bytes.Equal(im.Sector(s[1]), make([]byte, 2048)) {
		t.Errorf("s1 data sectors %v (allocated extent must have blocks, all zero)", s)
	}
	fe = im.Sector(lay.Entries["s2"].Sector)
	ad = fe[176+u32(fe, 168):]
	if u32(fe, 172) != 3*8 || u32(ad, 0) != 2<<30|2048 || u32(ad, 4) != 0 || u32(ad, 16) != 2<<30|2048 {
		t.Errorf("s2 short_ads % x", ad[:24])
	}
	if s := lay.Entries["s2"].DataSectors; len(s) != 3 || s[0] != 0 || s[2] != 0 {
		t.Errorf("s2 data sectors %v", s)
	}
	// Logical Blocks Recorded (ECMA-167 4/14.9.11): only recorded extents.
	for name, want := range map[string]uint64{"s1": 3, "s2": 2} {
		if got := u64(im.Sector(lay.Entries[name].Sector), 64); got != want {
			t.Errorf("%s: Logical Blocks Recorded %d, want %d", name, got, want)
		}
	}
}

func TestBuild_FIDsPerBlockLimit(t *testing.T) {
	var kids []Node
	for i := range 10 {
		kids = append(kids, File{Name: string(rune('a' + i)), Data: []byte{byte(i)}})
	}
	im, lay := mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: kids, FIDsPerBlockLimit: 3}})
	root := lay.Entries["."]
	if len(root.DataSectors) != 1 {
		t.Fatalf("root data sectors %v", root.DataSectors)
	}
	fe := im.Sector(root.Sector)
	size := u64(fe, 56)
	data := make([]byte, size)
	if _, err := im.ReadAt(data, int64(root.DataSectors[0])*2048); err != nil {
		t.Fatal(err)
	}
	// Parent FID plus 10: blocks of 3, 3, 3 and 2 FIDs, none crossing a block.
	counts := map[int]int{}
	for off := 0; off < len(data); {
		blk := off / 2048
		n := checkTag(t, "FID", data[off:], 257, 2, uint32(root.DataSectors[0]-uint64(lay.PartitionStart))+uint32(blk))
		l := 16 + n
		if (off+l-1)/2048 != blk {
			t.Errorf("FID at %d crosses a block boundary", off)
		}
		counts[blk]++
		off += l
	}
	if counts[0] != 3 || counts[1] != 3 || counts[2] != 3 || counts[3] != 2 {
		t.Errorf("FIDs per block %v", counts)
	}
}

func TestBuild_Errors(t *testing.T) {
	for name, s := range map[string]Spec{
		"metadata before 2.50":   {Revision: 0x0201, Metadata: true},
		"embedded too large":     {Root: Dir{Children: []Node{File{Name: "x", Data: make([]byte, 4096), Form: FormEmbedded}}}},
		"too many descriptors":   {Root: Dir{Children: []Node{File{Name: "x", Size: 300 * 2048, ExtentBytes: 2048, Pattern: func(int64) byte { return 1 }}}}},
		"unaligned sparse range": {Root: Dir{Children: []Node{File{Name: "x", Data: make([]byte, 8192), Sparse: []Range{{100, 2048}}}}}},
		"image too small":        {Sectors: 280},
		"EFE on 1.02":            {Revision: 0x0102, Root: Dir{Children: []Node{File{Name: "x", Extended: true}}}},
		"EFE directory on 1.02":  {Revision: 0x0102, Root: Dir{Extended: true}},
	} {
		if _, _, err := Build(s); err == nil {
			t.Errorf("%s: Build succeeded", name)
		}
	}
}

func TestTag_Fields(t *testing.T) {
	d := make([]byte, 64)
	for i := 16; i < len(d); i++ {
		d[i] = byte(i * 3)
	}
	Tag(261, 3, 0x01020304, d, 20)
	if u16(d, 0) != 261 || u16(d, 2) != 3 || d[5] != 0 || u16(d, 6) != 0 {
		t.Errorf("id %d version %d reserved %d serial %d", u16(d, 0), u16(d, 2), d[5], u16(d, 6))
	}
	if u16(d, 10) != 20 || u32(d, 12) != 0x01020304 {
		t.Errorf("CRC length %d location %#x", u16(d, 10), u32(d, 12))
	}
	if got, want := u16(d, 8), bitCRC(d[16:36]); got != want {
		t.Errorf("CRC %#04x, want %#04x", got, want)
	}
	if d[4] != tagSum(d) {
		t.Errorf("checksum %#02x, want %#02x", d[4], tagSum(d))
	}
	// CRC length 0 records CRC 0 (ECMA-167 3/7.2.6).
	Tag(8, 2, 0, d, 0)
	if u16(d, 8) != 0 || d[4] != tagSum(d) {
		t.Errorf("zero CRC length: CRC %#04x checksum ok %v", u16(d, 8), d[4] == tagSum(d))
	}
}

func TestRetag(t *testing.T) {
	im, lay := mustBuild(t, Spec{Revision: 0x0102})
	pvd := lay.MainVDS.PVD
	im.Patch(pvd, 24, []byte{9, 'X'}) // Volume Identifier
	b := im.Sector(pvd)
	if u16(b, 8) == bitCRC(b[16:16+int(u16(b, 10))]) {
		t.Fatal("patch left the CRC valid")
	}
	im.Patch(pvd, 12, []byte{99, 0, 0, 0}) // wrong location stays: Retag keeps it
	im.Retag(pvd, 0)
	b = im.Sector(pvd)
	checkTag(t, "retagged PVD", b, 1, 2, 99)

	// A FID inside directory data, at a byte offset within the sector.
	im, lay = mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: []Node{File{Name: "abc", Data: []byte{1}}}}})
	root := lay.Entries["."]
	s := root.DataSectors[0]
	child := 40 // the parent FID is 40 bytes (38 rounded up to 4)
	im.Patch(s, child+38+1, []byte("x"))
	im.Retag(s, child)
	checkTag(t, "retagged FID", im.Sector(s)[child:], 257, 2, uint32(s-uint64(lay.PartitionStart)))
}

func TestImage_ReadAtEOF(t *testing.T) {
	im := NewImage(2)
	if im.Size() != 4096 {
		t.Fatalf("Size %d", im.Size())
	}
	im.SetSector(1, []byte{1, 2, 3})
	p := make([]byte, 20)
	n, err := im.ReadAt(p, 4096-10)
	if n != 10 || !errors.Is(err, io.EOF) {
		t.Errorf("ReadAt across end: %d, %v", n, err)
	}
	if n, err = im.ReadAt(p, 4096); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("ReadAt at end: %d, %v", n, err)
	}
	if n, err = im.ReadAt(p, 5000); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("ReadAt beyond end: %d, %v", n, err)
	}
	if _, err = im.ReadAt(p, -1); err == nil {
		t.Error("ReadAt at -1 succeeded")
	}
	if n, err = im.ReadAt(p[:4], 2047); n != 4 || err != nil || !bytes.Equal(p[:4], []byte{0, 1, 2, 3}) {
		t.Errorf("ReadAt across sectors: %d, %v, % x", n, err, p[:4])
	}
	if n, err = im.ReadAt(p[:0], 4096); n != 0 || err != nil && !errors.Is(err, io.EOF) {
		t.Errorf("empty ReadAt at end: %d, %v", n, err)
	}
	im.Truncate(1)
	if n, err = im.ReadAt(p[:4], 2047); n != 1 || !errors.Is(err, io.EOF) {
		t.Errorf("after Truncate: %d, %v", n, err)
	}
	if s := im.Sector(1); !bytes.Equal(s, make([]byte, 2048)) {
		t.Errorf("sector beyond the end after Truncate is not zero")
	}
}

func TestImage_SectorIsCopy(t *testing.T) {
	im := NewImage(1)
	im.SetSector(0, []byte{1})
	s := im.Sector(0)
	s[0] = 7
	if im.Sector(0)[0] != 1 {
		t.Error("Sector returned the stored slice")
	}
}

func TestImage_PatternSectorsAndWriteFile(t *testing.T) {
	f := File{Name: "p", Size: 3*2048 + 1, Pattern: func(off int64) byte { return byte(off>>11) + 1 }}
	im, lay := mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: []Node{f}}})
	s := lay.Entries["p"].DataSectors[0]
	for i := range uint64(4) {
		b := im.Sector(s + i)
		if b[0] != byte(i)+1 {
			t.Errorf("pattern sector %d starts with %d", i, b[0])
		}
	}
	if b := im.Sector(s + 3); b[1] != 0 {
		t.Errorf("byte after the end of the file is %d, want 0", b[1])
	}
	im.Patch(s, 5, []byte{0xEE}) // overrides the pattern for that sector only
	if b := im.Sector(s); b[5] != 0xEE || b[6] != 1 {
		t.Errorf("patched pattern sector % x", b[:8])
	}

	path := filepath.Join(t.TempDir(), "img")
	if err := im.WriteFile(path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]byte, im.Size())
	if _, err := im.ReadAt(want, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("WriteFile bytes differ from ReadAt")
	}
}

func TestBuild_Deterministic(t *testing.T) {
	spec := Spec{
		Metadata: true, DuplicateMetadata: true,
		Root: Dir{Children: []Node{
			Dir{Name: "d", Children: []Node{File{Name: "f", Data: []byte("abc"), ModTime: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)}}},
			File{Name: "p", Size: 10000, Pattern: func(off int64) byte { return byte(off) }},
		}},
	}
	a, _ := mustBuild(t, spec)
	b, _ := mustBuild(t, spec)
	if a.Size() != b.Size() {
		t.Fatalf("sizes %d and %d", a.Size(), b.Size())
	}
	x, y := make([]byte, a.Size()), make([]byte, b.Size())
	if _, err := a.ReadAt(x, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ReadAt(y, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(x, y) {
		t.Error("two builds of the same Spec differ")
	}
}

func TestTimestamp(t *testing.T) {
	// ECMA-167 1/7.3; UDF 2.50 2.1.4.1: type 1, offset in minutes.
	tm := time.Date(2024, 2, 29, 23, 30, 15, 123456000, time.UTC)
	b := Timestamp(tm, 60)
	want := []byte{60, 0x10, 0xE8, 0x07, 3, 1, 0, 30, 15, 12, 34, 56}
	if !bytes.Equal(b[:], want) {
		t.Errorf("Timestamp(+60) = % x, want % x", b, want)
	}
	b = Timestamp(tm, -300)
	if tz := int16(u16(b[:], 0)<<4) >> 4; tz != -300 || b[0+1]>>4 != 1 || b[6] != 18 {
		t.Errorf("Timestamp(-300) = % x", b)
	}
	b = Timestamp(tm, -2047) // unspecified: recorded as the UTC wall time
	if u16(b[:], 0) != 0x1801 || b[6] != 23 {
		t.Errorf("Timestamp(-2047) = % x", b)
	}
	if b = Timestamp(time.Time{}, 0); b != [12]byte{} {
		t.Errorf("zero time = % x, want all zero", b)
	}
}

func TestDString(t *testing.T) {
	// ECMA-167 1/7.2.12, UDF 2.50 2.1.3: length byte last, includes the ID.
	b := DString("AB", 8, 8)
	if !bytes.Equal(b, []byte{8, 'A', 'B', 0, 0, 0, 0, 3}) {
		t.Errorf("DString(AB, 8, 8) = % x", b)
	}
	b = DString("ä", 8, 16)
	if !bytes.Equal(b, []byte{16, 0, 0xE4, 0, 0, 0, 0, 3}) {
		t.Errorf("DString(ae, 8, 16) = % x", b)
	}
	if b = DString("", 8, 8); !bytes.Equal(b, make([]byte, 8)) {
		t.Errorf("empty dstring = % x", b)
	}
	if b = DString("abcdefghij", 8, 8); b[7] != 7 || string(b[1:7]) != "abcdef" {
		t.Errorf("long dstring = % x, want truncated to 6 characters", b)
	}
	// Auto ID: 8 for Latin-1, 16 otherwise, surrogate pair for U+1F600.
	if got := CS0("\U0001F600", 0); !bytes.Equal(got, []byte{16, 0xD8, 0x3D, 0xDE, 0x00}) {
		t.Errorf("CS0(U+1F600) = % x", got)
	}
	if got := CS0("Gä", 0); !bytes.Equal(got, []byte{8, 'G', 0xE4}) {
		t.Errorf("CS0(Gae) = % x", got)
	}
}

func TestADs(t *testing.T) {
	// ECMA-167 4/14.14.1 to 4/14.14.3: type in the two top bits.
	if got := ShortAD(2048, 1, 7); !bytes.Equal(got, []byte{0, 8, 0, 0x40, 7, 0, 0, 0}) {
		t.Errorf("ShortAD = % x", got)
	}
	if got := LongAD(100, 3, 5, 1); !bytes.Equal(got, []byte{100, 0, 0, 0xC0, 5, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0}) {
		t.Errorf("LongAD = % x", got)
	}
	got := ExtAD(4096, 2048, 4096, 0, 9, 2)
	if len(got) != 20 || u32(got, 0) != 4096 || u32(got, 4) != 2048 || u32(got, 8) != 4096 || u32(got, 12) != 9 || u16(got, 16) != 2 {
		t.Errorf("ExtAD = % x", got)
	}
}

func TestBuild_EntryAndFIDFields(t *testing.T) {
	im, lay := mustBuild(t, Spec{Metadata: true, Root: Dir{Children: []Node{
		Dir{Name: "d1", Extended: true},
		Dir{Name: "d2", Children: []Node{Dir{Name: "d3"}}},
		File{Name: "efe", Data: bytes.Repeat([]byte{1}, 3000), Extended: true},
		File{Name: "fe", Data: []byte("x")},
	}}})
	// Directory link count: 1 plus one per child directory (ECMA-167 4/14.9.6).
	for p, want := range map[string]uint16{".": 3, "d1": 1, "d2": 2} {
		if got := u16(im.Sector(lay.Entries[p].Sector), 48); got != want {
			t.Errorf("%s: link count %d, want %d", p, got, want)
		}
	}
	if b := im.Sector(lay.Entries["d1"].Sector); u16(b, 0) != 266 {
		t.Errorf("Extended directory recorded with tag %d", u16(b, 0))
	}
	// Record Format, Record Display Attributes, Record Length all 0
	// (UDF 2.50 2.3.6.1 to 2.3.6.3).
	for _, p := range []string{".", "d1", "efe", "fe"} {
		if b := im.Sector(lay.Entries[p].Sector); !bytes.Equal(b[50:56], make([]byte, 6)) {
			t.Errorf("%s: record fields % x", p, b[50:56])
		}
	}
	// EFE: Object Size equals Information Length (4/14.17.11), Logical
	// Blocks Recorded at BP 72; FE: Logical Blocks Recorded at BP 64.
	efe := im.Sector(lay.Entries["efe"].Sector)
	if u64(efe, 56) != 3000 || u64(efe, 64) != 3000 || u64(efe, 72) != 2 {
		t.Errorf("efe: size %d object size %d blocks %d", u64(efe, 56), u64(efe, 64), u64(efe, 72))
	}
	if fe := im.Sector(lay.Entries["fe"].Sector); u64(fe, 64) != 1 {
		t.Errorf("fe: blocks recorded %d", u64(fe, 64))
	}

	// FIDs of the root: parent first, then the children in order.
	root := lay.Entries["."]
	rfe := im.Sector(root.Sector)
	data := make([]byte, u64(rfe, 56))
	if _, err := im.ReadAt(data, int64(root.DataSectors[0])*2048); err != nil {
		t.Fatal(err)
	}
	uniqueID := func(p string) uint64 {
		b := im.Sector(lay.Entries[p].Sector)
		if u16(b, 0) == 266 {
			return u64(b, 200)
		}
		return u64(b, 160)
	}
	dataBlock := uint32(root.DataSectors[0] - uint64(lay.PartitionStart) - uint64(lay.MetadataExtentStart))
	off := 0
	for i, c := range []struct {
		path  string
		chars uint8
		name  string
	}{{".", 0x0A, ""}, {"d1", 0x02, "d1"}, {"d2", 0x02, "d2"}, {"efe", 0, "efe"}, {"fe", 0, "fe"}} {
		f := data[off:]
		n := checkTag(t, "FID "+c.path, f, 257, 3, dataBlock)
		if u16(f, 16) != 1 || f[18] != c.chars || u16(f, 36) != 0 {
			t.Errorf("FID %d: version %d characteristics %#x L_IU %d", i, u16(f, 16), f[18], u16(f, 36))
		}
		if c.name != "" {
			if got := string(f[38+1 : 38+int(f[19])]); got != c.name || f[38] != 8 {
				t.Errorf("FID %d: name %q id %d", i, got, f[38])
			}
		} else if f[19] != 0 {
			t.Errorf("parent FID: L_FI %d", f[19])
		}
		icb := f[20:36] // long_ad; Implementation Use: flags, UDF Unique ID (UDF 2.50 2.3.4.3)
		e := lay.Entries[c.path]
		if u32(icb, 4) != e.Block || u16(icb, 8) != 1 || u32(icb, 0) != 2048 {
			t.Errorf("FID %d: ICB %d@%d ref %d", i, u32(icb, 0), u32(icb, 4), u16(icb, 8))
		}
		if u16(icb, 10) != 0 || uint64(u32(icb, 12)) != uniqueID(c.path) {
			t.Errorf("FID %d: impl use % x, unique id %d", i, icb[10:16], uniqueID(c.path))
		}
		off += 16 + n
	}
	if uniqueID(".") != 0 || uniqueID("d1") != 16 {
		t.Errorf("unique ids: root %d first child %d (UDF 2.50 3.2.1.1)", uniqueID("."), uniqueID("d1"))
	}
}

func TestBuild_LVID(t *testing.T) {
	virtual := make([]byte, 62)
	copy(virtual[2:], EntityID("*UDF Virtual Partition", UDFSuffix(0x0250)))
	im, lay := mustBuild(t, Spec{
		Metadata: true, DuplicateMetadata: true, ExtraMaps: []RawMap{{Type: 2, Body: virtual}},
		Root: Dir{Children: []Node{
			Dir{Name: "a", Children: []Node{File{Name: "f1"}, Symlink{Name: "l", Components: []PathComponent{{Type: 4}}}}},
			Dir{Name: "b"},
			File{Name: "f2", Data: make([]byte, 5000)},
			File{Name: "gone", Deleted: true},
		}},
	})
	b := im.Sector(lay.LVID)
	checkTag(t, "LVID", b, 9, 3, uint32(lay.LVID))
	if u32(b, 28) != 1 || u64(b, 40) != 16+5 {
		t.Errorf("integrity type %d, next unique id %d, want 1 and 21", u32(b, 28), u64(b, 40))
	}
	if u32(b, 72) != 3 || u32(b, 76) != 46 {
		t.Fatalf("N_P %d L_IU %d", u32(b, 72), u32(b, 76))
	}
	// Free Space Table then Size Table (ECMA-167 3/10.10; UDF 2.50 2.2.6.2,
	// 2.2.6.3); #FFFFFFFF for the virtual partition.
	used := 1 + 2*lay.MetadataBlocks + 1 + 3 // FEs, both copies, f2 data
	wantFree := []uint32{lay.PartitionLength - used, lay.MetadataBlocks - 11, 0xFFFFFFFF}
	wantSize := []uint32{lay.PartitionLength, lay.MetadataBlocks, 0xFFFFFFFF}
	for i := range 3 {
		if u32(b, 80+4*i) != wantFree[i] || u32(b, 92+4*i) != wantSize[i] {
			t.Errorf("partition %d: free %d size %d, want %d %d", i, u32(b, 80+4*i), u32(b, 92+4*i), wantFree[i], wantSize[i])
		}
	}
	iu := b[104:] // UDF 2.50 2.2.6.4
	if string(iu[1:9]) != ImplementationID || u32(iu, 32) != 3 || u32(iu, 36) != 3 {
		t.Errorf("impl %q files %d dirs %d, want 3 3", iu[1:9], u32(iu, 32), u32(iu, 36))
	}
	if u16(iu, 40) != 0x0250 || u16(iu, 42) != 0x0250 || u16(iu, 44) != 0x0250 {
		t.Errorf("revisions % x", iu[40:46])
	}
	if lay.Files != 3 || lay.Dirs != 3 {
		t.Errorf("Layout counts %d %d", lay.Files, lay.Dirs)
	}
}

func TestBuild_LargeExtents(t *testing.T) {
	// Extents of at most 2^30 minus one block (ECMA-167 4/14.14.1.1).
	const size = 2<<30 + 12345
	im, lay := mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: []Node{File{Name: "big", Size: size}}}})
	e := lay.Entries["big"]
	fe := im.Sector(e.Sector)
	ad := fe[176+u32(fe, 168):]
	want := []uint32{0x3FFFF800, 0x3FFFF800, size - 2*0x3FFFF800}
	if u32(fe, 172) != 24 || len(e.DataSectors) != 3 {
		t.Fatalf("L_AD %d, %d data sectors", u32(fe, 172), len(e.DataSectors))
	}
	for i, w := range want {
		if u32(ad, 8*i) != w {
			t.Errorf("ad %d: length %#x, want %#x", i, u32(ad, 8*i), w)
		}
	}
	if u64(fe, 56) != size || len(im.sectors) > 1000 {
		t.Errorf("size %d, %d stored sectors (zero data must not be stored)", u64(fe, 56), len(im.sectors))
	}
}

func TestBuild_Knobs(t *testing.T) {
	t.Run("anchor N-256 only", func(t *testing.T) {
		im, lay := mustBuild(t, Spec{Revision: 0x0102, Anchors: AnchorN256})
		last := uint64(im.Size()/2048) - 1
		if len(lay.Anchors) != 1 || lay.Anchors[0] != last-256 {
			t.Fatalf("anchors %v, N %d", lay.Anchors, last)
		}
		checkTag(t, "AVDP", im.Sector(last-256), 2, 2, uint32(last-256))
		zero := make([]byte, 2048)
		if !bytes.Equal(im.Sector(256), zero) || !bytes.Equal(im.Sector(last), zero) {
			t.Error("sector 256 or N is not blank")
		}
		if end := uint64(lay.PartitionStart) + uint64(lay.PartitionLength); end > last-256 {
			t.Errorf("partition ends at %d, after the anchor", end)
		}
	})
	t.Run("reserve placement", func(t *testing.T) {
		for place, want := range map[ReservePlace]uint64{ReserveLow: 48, ReserveNone: 0} {
			_, lay := mustBuild(t, Spec{Metadata: true, ReserveVDS: place})
			if lay.ReserveVDS.PVD != want {
				t.Errorf("place %d: reserve at %d, want %d", place, lay.ReserveVDS.PVD, want)
			}
		}
		_, lay := mustBuild(t, Spec{ReserveVDS: ReserveHigh})
		if lay.ReserveVDS.PVD != uint64(lay.PartitionStart)+uint64(lay.PartitionLength) {
			t.Errorf("high reserve at %d", lay.ReserveVDS.PVD)
		}
	})
	t.Run("metadata not allocated and several extents", func(t *testing.T) {
		var kids []Node
		for i := range 40 {
			kids = append(kids, File{Name: fmt.Sprint(i), Data: []byte{1}, Form: FormEmbedded})
		}
		im, lay := mustBuild(t, Spec{
			Metadata: true, DuplicateMetadata: true, MetadataExtents: 2, MetadataNotAllocated: 32,
			Root: Dir{Children: kids},
		})
		if len(lay.MetadataRuns) != 2 || len(lay.MirrorRuns) != 2 || lay.MetadataBlocks != 96 {
			t.Fatalf("runs %v mirror %v blocks %d", lay.MetadataRuns, lay.MirrorRuns, lay.MetadataBlocks)
		}
		r0, r1 := lay.MetadataRuns[0], lay.MetadataRuns[1]
		if r0.Start != 32 || r0.Blocks != 32 || r1.Blocks != 32 || r1.Start <= r0.Start+r0.Blocks || r1.Start%32 != 0 {
			t.Errorf("runs %v not 32 aligned with a gap", lay.MetadataRuns)
		}
		for _, c := range []struct {
			block uint32
			runs  []Run
		}{{lay.MetadataFile, lay.MetadataRuns}, {lay.MirrorFile, lay.MirrorRuns}} {
			fe := im.Sector(uint64(lay.PartitionStart) + uint64(c.block))
			ad := fe[216+u32(fe, 208):]
			if u32(fe, 212) != 24 || u64(fe, 56) != 96*2048 || u64(fe, 72) != 64 {
				t.Errorf("metadata entry %d: L_AD %d size %d blocks %d", c.block, u32(fe, 212), u64(fe, 56), u64(fe, 72))
			}
			for i, r := range c.runs {
				if u32(ad, 8*i) != r.Blocks*2048 || u32(ad, 8*i+4) != r.Start {
					t.Errorf("metadata ad %d: %#x@%d, want run %v", i, u32(ad, 8*i), u32(ad, 8*i+4), r)
				}
			}
			if u32(ad, 16) != 2<<30|32*2048 || u32(ad, 20) != 0 {
				t.Errorf("not allocated tail % x", ad[16:24])
			}
		}
		// An entry in the second run is found through it, in both copies.
		for p, e := range lay.Entries {
			if e.Block < 32 {
				continue
			}
			want := uint64(lay.PartitionStart) + uint64(r1.Start) + uint64(e.Block-32)
			if e.Sector != want {
				t.Errorf("%s: block %d at sector %d, want %d", p, e.Block, e.Sector, want)
			}
			mirror := uint64(lay.PartitionStart) + uint64(lay.MirrorRuns[1].Start) + uint64(e.Block-32)
			checkTag(t, p, im.Sector(e.Sector), 261, 3, e.Block)
			if !bytes.Equal(im.Sector(e.Sector), im.Sector(mirror)) {
				t.Errorf("%s: mirror copy differs", p)
			}
		}
	})
	t.Run("directory in several extents", func(t *testing.T) {
		var kids []Node
		for i := range 120 {
			kids = append(kids, File{Name: fmt.Sprintf("file-%03d", i), Data: []byte{1}})
		}
		im, lay := mustBuild(t, Spec{Revision: 0x0102, Root: Dir{Children: kids, ExtentBlocks: 1}})
		root := lay.Entries["."]
		fe := im.Sector(root.Sector)
		n := int(u32(fe, 172)) / 8
		if n < 3 || len(root.DataSectors) != n {
			t.Fatalf("%d short_ads, data sectors %v", n, root.DataSectors)
		}
		ad := fe[176+u32(fe, 168):]
		total := uint64(0)
		for i := range n {
			l := u32(ad, 8*i)
			if i < n-1 && l != 2048 {
				t.Errorf("ad %d length %d, want 2048", i, l)
			}
			if s := uint64(lay.PartitionStart) + uint64(u32(ad, 8*i+4)); s != root.DataSectors[i] {
				t.Errorf("ad %d at sector %d, layout %d", i, s, root.DataSectors[i])
			}
			if i > 0 && root.DataSectors[i] == root.DataSectors[i-1]+1 {
				t.Errorf("extents %d and %d are contiguous", i-1, i)
			}
			total += uint64(l)
		}
		if total != u64(fe, 56) {
			t.Errorf("extents hold %d bytes, size %d", total, u64(fe, 56))
		}
		// The first FID starting in the second extent names that block.
		var data []byte
		for _, s := range root.DataSectors {
			data = append(data, im.Sector(s)...)
		}
		off := 0
		for off < 2048 {
			off += 16 + int(u16(data[off:], 10))
		}
		checkTag(t, "FID in extent 2", data[off:], 257, 2, uint32(root.DataSectors[1]-uint64(lay.PartitionStart)))
	})
	t.Run("raw names are distinct keys", func(t *testing.T) {
		_, lay := mustBuild(t, Spec{Root: Dir{Children: []Node{
			File{NameBytes: []byte{8, 'a'}}, File{NameBytes: []byte{16, 0, 'a'}},
		}}})
		if _, ok := lay.Entries["\x08a"]; !ok {
			t.Errorf("no entry for raw name 08 61: %v", lay.Entries)
		}
		if _, ok := lay.Entries["\x10\x00a"]; !ok {
			t.Errorf("no entry for raw name 10 00 61")
		}
	})
}
