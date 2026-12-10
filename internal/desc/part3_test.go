package desc

import (
	"reflect"
	"testing"
	"time"
)

func TestParseAVDP(t *testing.T) {
	b := make([]byte, 2048)
	le.PutUint32(b[16:], 16*2048)
	le.PutUint32(b[20:], 32)
	le.PutUint32(b[24:], 16*2048)
	le.PutUint32(b[28:], 48)
	sealFull(b[:512], TagAVDP, 256)
	a, err := ParseAVDP(b, 256)
	if err != nil {
		t.Fatal(err)
	}
	if a.Main != (ExtentAD{Length: 32768, Location: 32}) || a.Reserve != (ExtentAD{Length: 32768, Location: 48}) {
		t.Fatalf("AVDP = %+v", a)
	}
	if a.Tag.ID != TagAVDP || a.Tag.Location != 256 {
		t.Fatalf("tag = %+v", a.Tag)
	}
	_, err = ParseAVDP(b, 257)
	wantCorrupt(t, err, "ECMA-167 3/7.2.8")
	_, err = ParseAVDP(b[:500], 256)
	wantCorrupt(t, err, "ECMA-167 3/7.2.6")
}

func TestParseAVDP_Short(t *testing.T) {
	// A valid tag whose CRC covers only part of the descriptor, in fewer
	// bytes than the 512 of figure 3/8.
	b := make([]byte, 100)
	seal(b, TagAVDP, 256, 16)
	_, err := ParseAVDP(b, 256)
	wantCorrupt(t, err, "ECMA-167 3/10.2")
}

func TestParseVDP(t *testing.T) {
	b := make([]byte, 2048)
	le.PutUint32(b[16:], 7)
	le.PutUint32(b[20:], 4096)
	le.PutUint32(b[24:], 900)
	sealFull(b[:512], TagVDP, 40)
	v, err := ParseVDP(b, 40)
	if err != nil {
		t.Fatal(err)
	}
	if v.VDSN != 7 || v.Next != (ExtentAD{Length: 4096, Location: 900}) {
		t.Fatalf("VDP = %+v", v)
	}
}

func TestParsePVD_Fields(t *testing.T) {
	b := make([]byte, 2048)
	le.PutUint32(b[16:], 1)
	le.PutUint32(b[20:], 2)
	b[24] = 8
	copy(b[25:], "RAPUNZEL")
	b[55] = 9
	le.PutUint16(b[56:], 1)
	le.PutUint16(b[58:], 4)
	le.PutUint16(b[60:], 2)
	le.PutUint16(b[62:], 3)
	le.PutUint32(b[64:], 1)
	le.PutUint32(b[68:], 5)
	b[72] = 8
	copy(b[73:], "3A7F00D2RAPUNZEL")
	b[199] = 17
	copy(b[201:], "OSTA Compressed Unicode")
	copy(b[265:], "OSTA Compressed Unicode")
	le.PutUint32(b[328:], 2048)
	le.PutUint32(b[332:], 500)
	le.PutUint32(b[336:], 4096)
	le.PutUint32(b[340:], 501)
	copy(b[344:], entityIDBytes(0, "*App"))
	copy(b[376:], timestampBytes(1, -2047, 2005, 11, 3, 9, 8, 7, 0, 0, 0))
	copy(b[388:], entityIDBytes(0, "*Apple Computer, Inc.", 1, 2))
	b[420] = 0xEE
	le.PutUint32(b[484:], 77)
	le.PutUint16(b[488:], 1)
	sealFull(b[:512], TagPVD, 32)

	p, err := ParsePVD(b, 32)
	if err != nil {
		t.Fatal(err)
	}
	if p.VDSN != 1 || p.Number != 2 || p.VolSeq != 1 || p.MaxVolSeq != 4 || p.Level != 2 || p.MaxLevel != 3 ||
		p.CharsetList != 1 || p.MaxCharsetList != 5 || p.PredecessorLocation != 77 || p.Flags != 1 {
		t.Fatalf("numeric fields: %+v", p)
	}
	if p.VolumeID[0] != 8 || string(p.VolumeID[1:9]) != "RAPUNZEL" || p.VolumeID[31] != 9 {
		t.Fatalf("VolumeID = %q", p.VolumeID)
	}
	if p.VolumeSetID[0] != 8 || p.VolumeSetID[127] != 17 {
		t.Fatalf("VolumeSetID = %q", p.VolumeSetID)
	}
	if !p.DescCharset.IsOSTACS0() || !p.ExplCharset.IsOSTACS0() {
		t.Fatal("charsets not OSTA CS0")
	}
	if p.Abstract != (ExtentAD{2048, 500}) || p.Copyright != (ExtentAD{4096, 501}) {
		t.Fatalf("abstract %+v copyright %+v", p.Abstract, p.Copyright)
	}
	if !p.AppID.Is("*App") || !p.ImplID.Is("*Apple Computer, Inc.") || p.ImplID.Suffix[1] != 2 {
		t.Fatalf("AppID %+v ImplID %+v", p.AppID, p.ImplID)
	}
	if got, ok := p.Recorded.Time(); !ok || !got.Equal(time.Date(2005, 11, 3, 9, 8, 7, 0, time.UTC)) {
		t.Fatalf("Recorded = %v, %v", got, ok)
	}
}

func TestParsePD_Fields(t *testing.T) {
	b := make([]byte, 2048)
	le.PutUint32(b[16:], 3)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 0)
	copy(b[24:], entityIDBytes(2, "+NSR03"))
	b[56] = 0x11
	b[183] = 0x22
	le.PutUint32(b[184:], 1)
	le.PutUint32(b[188:], 288)
	le.PutUint32(b[192:], 9520000)
	copy(b[196:], entityIDBytes(0, "*ImgBurn"))
	sealFull(b[:512], TagPD, 34)

	p, err := ParsePD(b, 34)
	if err != nil {
		t.Fatal(err)
	}
	if p.VDSN != 3 || p.Flags != 1 || p.Number != 0 || p.AccessType != 1 || p.Start != 288 || p.Length != 9520000 {
		t.Fatalf("PD = %+v", p)
	}
	if !p.Contents.Is("+NSR03") || p.Contents.Flags != 2 || !p.ImplID.Is("*ImgBurn") {
		t.Fatalf("Contents %+v ImplID %+v", p.Contents, p.ImplID)
	}
	if p.ContentsUse[0] != 0x11 || p.ContentsUse[127] != 0x22 {
		t.Fatal("ContentsUse misplaced")
	}
}

// lvdBytes builds a Logical Volume Descriptor with the given map table.
func lvdBytes(numMaps uint32, maps []byte) []byte {
	b := make([]byte, 2048)
	le.PutUint32(b[16:], 4)
	copy(b[21:], "OSTA Compressed Unicode")
	b[84] = 8
	copy(b[85:], "Frau Holle")
	le.PutUint32(b[212:], 2048)
	copy(b[216:], entityIDBytes(0, "*OSTA UDF Compliant", 0x50, 0x02, 0x03))
	// Logical Volume Contents Use: long_ad of the FSD, block 0 of ref 1.
	le.PutUint32(b[248:], 4096)
	le.PutUint32(b[252:], 0)
	le.PutUint16(b[256:], 1)
	le.PutUint32(b[264:], uint32(len(maps)))
	le.PutUint32(b[268:], numMaps)
	copy(b[272:], entityIDBytes(0, "*ZJMedia"))
	b[304] = 0x33
	le.PutUint32(b[432:], 4096)
	le.PutUint32(b[436:], 64)
	copy(b[440:], maps)
	sealFull(b[:440+len(maps)], TagLVD, 35)
	return b
}

func type1Map(volSeq, number uint16) []byte {
	m := make([]byte, 6)
	m[0], m[1] = 1, 6
	le.PutUint16(m[2:], volSeq)
	le.PutUint16(m[4:], number)
	return m
}

func metadataMap(number uint16, file, mirror, bitmap, alloc uint32, align uint16, flags uint8) []byte {
	m := make([]byte, 64)
	m[0], m[1] = 2, 64
	copy(m[4:], entityIDBytes(0, MetadataPartitionID, 0x50, 0x02))
	le.PutUint16(m[36:], 1)
	le.PutUint16(m[38:], number)
	le.PutUint32(m[40:], file)
	le.PutUint32(m[44:], mirror)
	le.PutUint32(m[48:], bitmap)
	le.PutUint32(m[52:], alloc)
	le.PutUint16(m[56:], align)
	m[58] = flags
	return m
}

func TestParseLVD_Maps(t *testing.T) {
	maps := append(type1Map(1, 0), metadataMap(0, 0, 9520806, 0xFFFFFFFF, 32, 32, 1)...)
	l, err := ParseLVD(lvdBytes(2, maps), 35)
	if err != nil {
		t.Fatal(err)
	}
	if l.VDSN != 4 || l.BlockSize != 2048 || l.MapTableLength != 70 || l.NumMaps != 2 || l.ImplUse[0] != 0x33 {
		t.Fatalf("LVD = %+v", l)
	}
	if !l.DescCharset.IsOSTACS0() || l.LogicalVolumeID[0] != 8 || string(l.LogicalVolumeID[1:11]) != "Frau Holle" {
		t.Fatalf("charset or identifier: %+v %q", l.DescCharset, l.LogicalVolumeID)
	}
	if !l.Domain.Is("*OSTA UDF Compliant") || l.Domain.UDFRevision() != 0x0250 || !l.ImplID.Is("*ZJMedia") {
		t.Fatalf("Domain %+v ImplID %+v", l.Domain, l.ImplID)
	}
	if l.FileSet.Length != 4096 || l.FileSet.Location != (LBAddr{Block: 0, Partition: 1}) {
		t.Fatalf("FileSet = %+v", l.FileSet)
	}
	if l.Integrity != (ExtentAD{4096, 64}) {
		t.Fatalf("Integrity = %+v", l.Integrity)
	}
	want := []PartitionMap{
		{Type: 1, Length: 6, VolSeq: 1, Number: 0},
		{
			Type: 2, Length: 64, VolSeq: 1, Number: 0,
			TypeID:   ParseEntityID(entityIDBytes(0, MetadataPartitionID, 0x50, 0x02)),
			Metadata: &MetadataMap{File: 0, Mirror: 9520806, Bitmap: 0xFFFFFFFF, AllocUnit: 32, AlignUnit: 32, Flags: 1},
		},
	}
	if !reflect.DeepEqual(l.Maps, want) {
		t.Fatalf("Maps = %+v, want %+v", l.Maps, want)
	}
	if !l.Maps[1].Metadata.Duplicate() {
		t.Fatal("Duplicate() = false")
	}
	if (MetadataMap{Flags: 0xFE}).Duplicate() {
		t.Fatal("Duplicate() true with bit 0 clear")
	}
}

func TestParseLVD_OtherType2Map(t *testing.T) {
	m := make([]byte, 64)
	m[0], m[1] = 2, 64
	copy(m[4:], entityIDBytes(0, "*UDF Sparable Partition", 0x50, 0x02))
	le.PutUint16(m[36:], 1)
	le.PutUint16(m[38:], 3)
	l, err := ParseLVD(lvdBytes(1, m), 35)
	if err != nil {
		t.Fatal(err)
	}
	pm := l.Maps[0]
	if pm.Metadata != nil || !pm.TypeID.Is("*UDF Sparable Partition") || pm.VolSeq != 1 || pm.Number != 3 {
		t.Fatalf("map = %+v", pm)
	}
}

func TestParseLVD_BadMapLength(t *testing.T) {
	m := type1Map(2, 0)
	m[1] = 8
	_, err := ParseLVD(lvdBytes(1, append(m, 0, 0)), 35)
	wantCorrupt(t, err, "ECMA-167 3/10.7.2.2")

	m2 := metadataMap(0, 0, 1, 2, 32, 32, 0)
	m2[1] = 6
	_, err = ParseLVD(lvdBytes(1, m2), 35)
	wantCorrupt(t, err, "ECMA-167 3/10.7.3.2")

	m3 := []byte{7, 1, 0, 0}
	_, err = ParseLVD(lvdBytes(1, m3), 35)
	wantCorrupt(t, err, "ECMA-167 3/10.7.1.2")
}

func TestParseLVD_MapTableTooLong(t *testing.T) {
	b := lvdBytes(1, type1Map(1, 0))
	le.PutUint32(b[264:], 2048-440+1)
	sealFull(b[:446], TagLVD, 35)
	_, err := ParseLVD(b, 35)
	wantCorrupt(t, err, "ECMA-167 3/10.6.8")

	le.PutUint32(b[264:], 0xFFFFFFFF)
	sealFull(b[:446], TagLVD, 35)
	_, err = ParseLVD(b, 35)
	wantCorrupt(t, err, "ECMA-167 3/10.6.8")
}

func TestParseLVD_CountMismatch(t *testing.T) {
	// Two maps announced, one recorded in the table.
	_, err := ParseLVD(lvdBytes(2, type1Map(1, 4)), 35)
	wantCorrupt(t, err, "ECMA-167 3/10.6.13")
	// A map that runs past the Map Table Length.
	_, err = ParseLVD(lvdBytes(1, metadataMap(0, 0, 1, 2, 32, 32, 0)[:40]), 35)
	wantCorrupt(t, err, "ECMA-167 3/10.6.13")
	// Zero maps announced: an empty table is valid.
	l, err := ParseLVD(lvdBytes(0, nil), 35)
	if err != nil || len(l.Maps) != 0 {
		t.Fatalf("empty table: %+v, %v", l.Maps, err)
	}
}

func lvidBytes(np uint32, liu uint32) []byte {
	b := make([]byte, 2048)
	copy(b[16:], timestampBytes(1, 60, 2019, 3, 4, 5, 6, 7, 0, 0, 0))
	le.PutUint32(b[28:], 1)
	le.PutUint32(b[32:], 6144)
	le.PutUint32(b[36:], 21)
	le.PutUint64(b[40:], 1234) // Logical Volume Contents Use: next Unique ID
	le.PutUint32(b[72:], np)
	le.PutUint32(b[76:], liu)
	for i := range np {
		le.PutUint32(b[80+4*i:], 100+i)
		le.PutUint32(b[80+4*np+4*i:], 9520000+i)
	}
	iu := b[80+8*np:]
	copy(iu, entityIDBytes(0, "*ZJMedia"))
	le.PutUint32(iu[32:], 101)
	le.PutUint32(iu[36:], 18)
	le.PutUint16(iu[40:], 0x0250)
	le.PutUint16(iu[42:], 0x0250)
	le.PutUint16(iu[44:], 0x0250)
	sealFull(b[:80+8*np+liu], TagLVID, 19)
	return b
}

func TestParseLVID_ImplUse(t *testing.T) {
	l, err := ParseLVID(lvidBytes(2, 46), 19)
	if err != nil {
		t.Fatal(err)
	}
	if l.IntegrityType != 1 || l.NumPartitions != 2 || l.ImplUseLength != 46 || l.Next != (ExtentAD{6144, 21}) {
		t.Fatalf("LVID = %+v", l)
	}
	if !reflect.DeepEqual(l.FreeSpace, []uint32{100, 101}) || !reflect.DeepEqual(l.Size, []uint32{9520000, 9520001}) {
		t.Fatalf("tables %v %v", l.FreeSpace, l.Size)
	}
	want := LVIDImplUse{ImplID: ParseEntityID(entityIDBytes(0, "*ZJMedia")), Files: 101, Dirs: 18, MinRead: 0x0250, MinWrite: 0x0250, MaxWrite: 0x0250}
	if l.Impl == nil || *l.Impl != want {
		t.Fatalf("Impl = %+v, want %+v", l.Impl, want)
	}
	if got, ok := l.Recorded.Time(); !ok || !got.Equal(time.Date(2019, 3, 4, 4, 6, 7, 0, time.UTC)) {
		t.Fatalf("Recorded = %v, %v", got, ok)
	}

	short, err := ParseLVID(lvidBytes(1, 45), 19)
	if err != nil {
		t.Fatal(err)
	}
	if short.Impl != nil {
		t.Fatalf("Impl set with L_IU 45: %+v", short.Impl)
	}
}

func TestParseLVID_TooLong(t *testing.T) {
	b := lvidBytes(1, 46)
	le.PutUint32(b[76:], 2048)
	sealFull(b[:200], TagLVID, 19)
	_, err := ParseLVID(b, 19)
	wantCorrupt(t, err, "ECMA-167 3/10.10")

	le.PutUint32(b[72:], 0x40000000)
	le.PutUint32(b[76:], 0)
	sealFull(b[:200], TagLVID, 19)
	_, err = ParseLVID(b, 19)
	wantCorrupt(t, err, "ECMA-167 3/10.10")
}

func TestParseTD(t *testing.T) {
	b := make([]byte, 2048)
	sealFull(b[:512], TagTD, 37)
	tag, err := ParseTD(b, 37)
	if err != nil || tag.ID != TagTD {
		t.Fatalf("ParseTD = %+v, %v", tag, err)
	}
	_, err = ParseTD(b, 38)
	wantCorrupt(t, err, "ECMA-167 3/7.2.8")
}
