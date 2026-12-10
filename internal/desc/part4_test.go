package desc

import (
	"bytes"
	"reflect"
	"testing"
)

// distinctTimestamp returns the bytes of a type 1 timestamp whose fields all
// differ from each other and from those of distinctTimestamp(m) for m != n,
// and the Timestamp they encode.
func distinctTimestamp(n uint8) ([]byte, Timestamp) {
	tz := 60 + int(n)
	b := timestampBytes(1, tz, 2000+int16(n), 1+n, 2+n, 3+n, 4+n, 5+n, 6+n, 7+n, 8+n)
	return b, Timestamp{
		TypeAndTimezone: 1<<12 | uint16(tz), Year: 2000 + int16(n), Month: 1 + n, Day: 2 + n, Hour: 3 + n,
		Minute: 4 + n, Second: 5 + n, Centiseconds: 6 + n, HundredsOfMicroseconds: 7 + n, Microseconds: 8 + n,
	}
}

func icbTagBytes(strategy uint16, fileType uint8, flags uint16) []byte {
	b := make([]byte, 20)
	le.PutUint32(b[0:], 1)
	le.PutUint16(b[4:], strategy)
	le.PutUint16(b[6:], 0x0102)
	le.PutUint16(b[8:], 1)
	b[11] = fileType
	le.PutUint32(b[12:], 44)
	le.PutUint16(b[16:], 1)
	le.PutUint16(b[18:], flags)
	return b
}

func TestParseFSD(t *testing.T) {
	b := make([]byte, 2048)
	tsb, ts := distinctTimestamp(18)
	copy(b[16:], tsb)
	le.PutUint16(b[28:], 2)
	le.PutUint16(b[30:], 3)
	le.PutUint32(b[32:], 1)
	le.PutUint32(b[36:], 6)
	le.PutUint32(b[40:], 7)
	le.PutUint32(b[44:], 8)
	// File Set Identifier with an overlong length byte (design 3.3 quirk 3):
	// not decoded, so it does not matter.
	b[304] = 16
	b[335] = 37
	copy(b[400:], longADBytes(Recorded, 2048, 2, 1))
	copy(b[416:], entityIDBytes(0, "*OSTA UDF Compliant", 0x50, 0x02, 0x03))
	copy(b[448:], longADBytes(Recorded, 0, 0, 0))
	copy(b[464:], longADBytes(Recorded, 2048, 7, 1))
	sealFull(b[:512], TagFSD, 0)
	f, err := ParseFSD(b, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.Level != 2 || f.MaxLevel != 3 || f.CharsetList != 1 || f.MaxCharsetList != 6 || f.FileSetNumber != 7 || f.FileSetDescNumber != 8 {
		t.Fatalf("FSD = %+v", f)
	}
	if f.Root.Location != (LBAddr{2, 1}) || f.Root.Length != 2048 || f.Next.Length != 0 || f.StreamDir.Location != (LBAddr{7, 1}) {
		t.Fatalf("Root %+v Next %+v StreamDir %+v", f.Root, f.Next, f.StreamDir)
	}
	if !f.Domain.Is("*OSTA UDF Compliant") || f.Domain.DomainFlags() != 3 {
		t.Fatalf("Domain = %+v", f.Domain)
	}
	if f.Recorded != ts {
		t.Fatalf("Recorded = %+v", f.Recorded)
	}
	_, err = ParseFSD(b, 1)
	wantCorrupt(t, err, "ECMA-167 4/7.2.8")
}

func TestICBTag_Fields(t *testing.T) {
	it := ParseICBTag(icbTagBytes(4096, 4, 0x0803))
	want := ICBTag{PriorEntries: 1, Strategy: 4096, StrategyParam: 0x0102, MaxEntries: 1, FileType: 4, Parent: LBAddr{44, 1}, Flags: 0x0803}
	if it != want {
		t.Fatalf("ParseICBTag = %+v, want %+v", it, want)
	}
	if it.Form() != FormEmbedded {
		t.Fatalf("Form() = %d, want 3", it.Form())
	}
}

// feBytes builds a File Entry with lenEA bytes of extended attributes and the
// allocation descriptors ad, in a 2048-byte block.
func feBytes(loc uint32, lenEA int, ad []byte) []byte {
	b := make([]byte, 2048)
	copy(b[16:], icbTagBytes(4, 5, FormShort))
	le.PutUint32(b[36:], 1000)
	le.PutUint32(b[40:], 1001)
	le.PutUint32(b[44:], 0x14A5)
	le.PutUint16(b[48:], 1)
	le.PutUint64(b[56:], 1073565696)
	le.PutUint64(b[64:], 524202)
	for i, off := range []int{72, 84, 96} {
		tsb, _ := distinctTimestamp(uint8(1 + i))
		copy(b[off:], tsb)
	}
	le.PutUint32(b[108:], 1)
	copy(b[112:], longADBytes(Recorded, 2048, 5, 0))
	copy(b[128:], entityIDBytes(0, "*Apple Computer, Inc."))
	le.PutUint64(b[160:], 16)
	le.PutUint32(b[168:], uint32(lenEA))
	le.PutUint32(b[172:], uint32(len(ad)))
	for i := range lenEA {
		b[176+i] = 0xEA
	}
	copy(b[176+lenEA:], ad)
	sealFull(b[:176+lenEA+len(ad)], TagFE, loc)
	return b
}

func efeBytes(loc uint32, lenEA int, ad []byte) []byte {
	b := make([]byte, 2048)
	copy(b[16:], icbTagBytes(4, 5, FormLong))
	le.PutUint32(b[36:], 0xFFFFFFFF)
	le.PutUint32(b[40:], 0xFFFFFFFE)
	le.PutUint32(b[44:], 0x1CE7)
	le.PutUint16(b[48:], 2)
	le.PutUint64(b[56:], 13725560832)
	le.PutUint64(b[64:], 13725560833)
	le.PutUint64(b[72:], 6701934)
	for i, off := range []int{80, 92, 104, 116} {
		tsb, _ := distinctTimestamp(uint8(11 + i))
		copy(b[off:], tsb)
	}
	le.PutUint32(b[128:], 1)
	copy(b[136:], longADBytes(Recorded, 2048, 6, 1))
	copy(b[152:], longADBytes(Recorded, 2048, 8, 1))
	copy(b[168:], entityIDBytes(0, "*ImgBurn"))
	le.PutUint64(b[200:], 17)
	le.PutUint32(b[208:], uint32(lenEA))
	le.PutUint32(b[212:], uint32(len(ad)))
	for i := range lenEA {
		b[216+i] = 0xEA
	}
	copy(b[216+lenEA:], ad)
	sealFull(b[:216+lenEA+len(ad)], TagEFE, loc)
	return b
}

func TestParseEntry_FEWithEA(t *testing.T) {
	ad := shortADBytes(Recorded, 1073565696, 300)
	b := feBytes(12, 40, ad)
	if !bytes.Equal(b[216:216+len(ad)], ad) {
		t.Fatal("fixture: AD not at 216")
	}
	e, err := ParseEntry(b, 12)
	if err != nil {
		t.Fatal(err)
	}
	if e.Extended || e.LenEA != 40 || e.LenAD != 8 || !bytes.Equal(e.AD, ad) {
		t.Fatalf("FE: Extended %v LenEA %d LenAD %d AD % x", e.Extended, e.LenEA, e.LenAD, e.AD)
	}
	if e.ICB.FileType != 5 || e.ICB.Strategy != 4 || e.UID != 1000 || e.GID != 1001 || e.Permissions != 0x14A5 ||
		e.LinkCount != 1 || e.InfoLength != 1073565696 || e.BlocksRecorded != 524202 || e.ObjectSize != 0 ||
		e.Checkpoint != 1 || e.UniqueID != 16 {
		t.Fatalf("FE fields: %+v", e)
	}
	_, access := distinctTimestamp(1)
	_, mod := distinctTimestamp(2)
	_, attr := distinctTimestamp(3)
	if e.Access != access || e.Modification != mod || e.Attribute != attr || e.Creation != (Timestamp{}) {
		t.Fatalf("FE times: %+v %+v %+v %+v", e.Access, e.Modification, e.Attribute, e.Creation)
	}
	if e.EAICB.Location != (LBAddr{5, 0}) || e.StreamDir != (LongAD{}) || !e.ImplID.Is("*Apple Computer, Inc.") {
		t.Fatalf("FE EAICB %+v StreamDir %+v ImplID %+v", e.EAICB, e.StreamDir, e.ImplID)
	}
}

func TestParseEntry_EFEWithEA(t *testing.T) {
	ad := cat(longADBytes(Recorded, 1<<30-2048, 1000, 0), longADBytes(Recorded, 4096, 600000, 0))
	b := efeBytes(3, 40, ad)
	if !bytes.Equal(b[256:256+len(ad)], ad) {
		t.Fatal("fixture: AD not at 256")
	}
	e, err := ParseEntry(b, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Extended || e.LenEA != 40 || e.LenAD != 32 || !bytes.Equal(e.AD, ad) {
		t.Fatalf("EFE: Extended %v LenEA %d LenAD %d AD % x", e.Extended, e.LenEA, e.LenAD, e.AD)
	}
	if e.InfoLength != 13725560832 || e.ObjectSize != 13725560833 || e.BlocksRecorded != 6701934 || e.LinkCount != 2 ||
		e.Permissions != 0x1CE7 || e.Checkpoint != 1 || e.UniqueID != 17 || e.ICB.Form() != FormLong {
		t.Fatalf("EFE fields: %+v", e)
	}
	_, access := distinctTimestamp(11)
	_, mod := distinctTimestamp(12)
	_, creation := distinctTimestamp(13)
	_, attr := distinctTimestamp(14)
	if e.Access != access || e.Modification != mod || e.Creation != creation || e.Attribute != attr || e.UID != 0xFFFFFFFF || e.GID != 0xFFFFFFFE {
		t.Fatalf("EFE times: %+v", e)
	}
	if e.EAICB.Location != (LBAddr{6, 1}) || e.StreamDir.Location != (LBAddr{8, 1}) || !e.ImplID.Is("*ImgBurn") {
		t.Fatalf("EFE EAICB %+v StreamDir %+v ImplID %+v", e.EAICB, e.StreamDir, e.ImplID)
	}
	e.AD[0] ^= 0xFF
	if b[256] != ad[0] {
		t.Fatal("AD aliases the input")
	}
}

func TestParseEntry_Overflow(t *testing.T) {
	b := feBytes(12, 0, shortADBytes(Recorded, 2048, 300))
	le.PutUint32(b[172:], 2048-176+1)
	sealFull(b[:184], TagFE, 12)
	_, err := ParseEntry(b, 12)
	wantCorrupt(t, err, "ECMA-167 4/14.9")

	le.PutUint32(b[168:], 0xFFFFFFFF)
	le.PutUint32(b[172:], 0xFFFFFFFF)
	sealFull(b[:184], TagFE, 12)
	_, err = ParseEntry(b, 12)
	wantCorrupt(t, err, "ECMA-167 4/14.9")

	e := efeBytes(3, 40, nil)
	le.PutUint32(e[212:], 2048-216-40+1)
	sealFull(e[:256], TagEFE, 3)
	_, err = ParseEntry(e, 3)
	wantCorrupt(t, err, "ECMA-167 4/14.17")
}

func TestParseEntry_WrongTag(t *testing.T) {
	b := make([]byte, 512)
	sealFull(b, TagFSD, 4)
	_, err := ParseEntry(b, 4)
	wantCorrupt(t, err, "ECMA-167 4/7.2.1")
	_, err = ParseEntry(feBytes(12, 0, nil), 13)
	wantCorrupt(t, err, "ECMA-167 4/7.2.8")
}

func TestParseIE(t *testing.T) {
	b := make([]byte, 2048)
	copy(b[16:], icbTagBytes(4096, 3, 0))
	copy(b[36:], longADBytes(Recorded, 2048, 99, 1))
	sealFull(b[:52], TagIE, 50)
	ie, err := ParseIE(b, 50)
	if err != nil {
		t.Fatal(err)
	}
	if ie.ICB.FileType != 3 || ie.ICB.Strategy != 4096 || ie.Indirect.Location != (LBAddr{99, 1}) || ie.Indirect.Length != 2048 {
		t.Fatalf("IE = %+v", ie)
	}
	_, err = ParseIE(b[:51], 50)
	wantCorrupt(t, err, "ECMA-167 4/7.2.6")
}

func TestParseTE(t *testing.T) {
	b := make([]byte, 2048)
	copy(b[16:], icbTagBytes(4096, 11, 0))
	sealFull(b[:36], TagTE, 51)
	tag, err := ParseTE(b, 51)
	if err != nil || tag.ID != TagTE {
		t.Fatalf("ParseTE = %+v, %v", tag, err)
	}
	_, err = ParseTE(b, 50)
	wantCorrupt(t, err, "ECMA-167 4/7.2.8")
}

func TestParseAED(t *testing.T) {
	ad := cat(shortADBytes(Recorded, 2048, 10), shortADBytes(Recorded, 4096, 20))
	b := make([]byte, 2048)
	le.PutUint32(b[16:], 0)
	le.PutUint32(b[20:], uint32(len(ad)))
	copy(b[24:], ad)
	// UDF 2.50 2.3.11.1: the CRC length is 8 or 8 + L_AD.
	seal(b, TagAED, 70, 8)
	a, err := ParseAED(b, 70)
	if err != nil {
		t.Fatal(err)
	}
	if a.Previous != 0 || a.LenAD != 16 || !bytes.Equal(a.AD, ad) {
		t.Fatalf("AED = %+v", a)
	}
	seal(b, TagAED, 70, 8+len(ad))
	if _, err := ParseAED(b, 70); err != nil {
		t.Fatal(err)
	}

	le.PutUint32(b[20:], 2048-24+1)
	seal(b, TagAED, 70, 8)
	_, err = ParseAED(b, 70)
	wantCorrupt(t, err, "ECMA-167 4/14.5.3")
	le.PutUint32(b[20:], 0xFFFFFFFF)
	seal(b, TagAED, 70, 8)
	_, err = ParseAED(b, 70)
	wantCorrupt(t, err, "ECMA-167 4/14.5.3")
}

// fidBytes builds a FID with the given characteristics, identifier and
// implementation use, padded per 4/14.4.9, followed by trailing bytes. The
// CRC covers crcLen bytes after the tag; -1 means the padded size minus 16.
func fidBytes(loc uint32, chars uint8, ident, implUse []byte, crcLen int, trailing int) []byte {
	n := 38 + len(implUse) + len(ident)
	size := (n + 3) &^ 3
	b := make([]byte, size+trailing)
	le.PutUint16(b[16:], 1)
	b[18] = chars
	b[19] = byte(len(ident))
	copy(b[20:], longADBytes(Recorded, 2048, 5, 1, 0, 0, 7, 0, 0, 0))
	le.PutUint16(b[36:], uint16(len(implUse)))
	copy(b[38:], implUse)
	copy(b[38+len(implUse):], ident)
	for i := size; i < len(b); i++ {
		b[i] = 0x5A
	}
	if crcLen < 0 {
		crcLen = size - 16
	}
	seal(b, TagFID, loc, crcLen)
	return b
}

func TestParseFID_Padding(t *testing.T) {
	// 38 + 0 + 9 = 47, padded to 48.
	ident := []byte("\x08VIDEO_TS")
	b := fidBytes(2, FIDDirectory, ident, nil, -1, 100)
	f, err := ParseFID(b, 2)
	if err != nil {
		t.Fatal(err)
	}
	if f.Size != 48 || f.Version != 1 || f.Characteristics != FIDDirectory || !bytes.Equal(f.Identifier, ident) || len(f.ImplUse) != 0 {
		t.Fatalf("FID = %+v", f)
	}
	if f.ICB.Location != (LBAddr{5, 1}) || f.ICB.ImplUse[2] != 7 {
		t.Fatalf("ICB = %+v", f.ICB)
	}

	// 38 + 32 + 10 = 80, already a multiple of 4.
	impl := entityIDBytes(0, "*ImgBurn")
	ident = []byte("\x08INDEX.BDM")
	f, err = ParseFID(fidBytes(2, 0, ident, impl, -1, 0), 2)
	if err != nil {
		t.Fatal(err)
	}
	if f.Size != 80 || !bytes.Equal(f.ImplUse, impl) || !bytes.Equal(f.Identifier, ident) {
		t.Fatalf("FID = %+v", f)
	}
}

func TestParseFID_CRCLengthUnpadded(t *testing.T) {
	// winiso: CRC length = 38 + L_IU + L_FI - 16, without the padding
	// (design 3.3 quirk 1).
	ident := []byte("\x10\x00I\x00N\x00D\x00E\x00X\x00.")
	b := fidBytes(1, 0, ident, nil, 38+len(ident)-16, 0)
	if le.Uint16(b[10:]) != 35 || len(b) != 52 {
		t.Fatalf("fixture: CRC length %d size %d", le.Uint16(b[10:]), len(b))
	}
	f, err := ParseFID(b, 1)
	if err != nil {
		t.Fatalf("unpadded CRC length rejected: %v", err)
	}
	if f.Size != 52 {
		t.Fatalf("Size = %d, want 52", f.Size)
	}
	// A CRC length that reaches into the next FID is rejected.
	b = fidBytes(1, 0, ident, nil, 52-16+4, 16)
	_, err = ParseFID(b, 1)
	wantCorrupt(t, err, "ECMA-167 4/7.2.6")
}

func TestParseFID_ParentRules(t *testing.T) {
	f, err := ParseFID(fidBytes(2, FIDParent|FIDDirectory, nil, nil, -1, 0), 2)
	if err != nil {
		t.Fatal(err)
	}
	if f.Size != 40 || len(f.Identifier) != 0 {
		t.Fatalf("parent FID = %+v", f)
	}
	_, err = ParseFID(fidBytes(2, FIDParent, nil, nil, -1, 0), 2)
	wantCorrupt(t, err, "ECMA-167 4/14.4.3")
	_, err = ParseFID(fidBytes(2, FIDParent|FIDDirectory, []byte("\x08X"), nil, -1, 0), 2)
	wantCorrupt(t, err, "ECMA-167 4/14.4.4")
}

func TestParseFID_Truncated(t *testing.T) {
	b := fidBytes(2, 0, []byte("\x08VIDEO_TS.IFO"), nil, -1, 0)
	_, err := ParseFID(b[:len(b)-1], 2)
	wantCorrupt(t, err, "ECMA-167 4/14.4.9")
	_, err = ParseFID(b[:37], 2)
	wantCorrupt(t, err, "ECMA-167 4/14.4")
	_, err = ParseFID(b[:10], 2)
	wantCorrupt(t, err, "ECMA-167 4/14.4")
	_, err = ParseFID(b, 3)
	wantCorrupt(t, err, "ECMA-167 4/7.2.8")
}

func TestParsePathname_Types(t *testing.T) {
	b := cat(
		[]byte{1, 0, 0, 0},
		[]byte{2, 0, 0, 0},
		[]byte{3, 0, 0, 0},
		[]byte{4, 0, 0, 0},
		[]byte{5, 4, 0, 0, 8, 'a', 'b', 'c'},
		[]byte{5, 2, 3, 0, 8, 'z'},
		[]byte{1, 3, 0, 0, 8, 'C', ':'},
	)
	got, err := ParsePathname(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []PathComponent{
		{Type: 1, Identifier: []byte{}},
		{Type: 2, Identifier: []byte{}},
		{Type: 3, Identifier: []byte{}},
		{Type: 4, Identifier: []byte{}},
		{Type: 5, Identifier: []byte("\x08abc")},
		{Type: 5, Identifier: []byte("\x08z"), Version: 3},
		{Type: 1, Identifier: []byte("\x08C:")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParsePathname = %+v, want %+v", got, want)
	}
	if got, err := ParsePathname(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty pathname: %+v, %v", got, err)
	}

	bad := []struct {
		b       []byte
		section string
	}{
		{[]byte{5, 4, 0, 0, 8, 'a'}, "ECMA-167 4/14.16.1"},
		{[]byte{5, 0}, "ECMA-167 4/14.16.1"},
		{[]byte{0, 0, 0, 0}, "ECMA-167 4/14.16.1.1"},
		{[]byte{6, 0, 0, 0}, "ECMA-167 4/14.16.1.1"},
		{[]byte{3, 1, 0, 0, 'x'}, "ECMA-167 4/14.16.1.2"},
		{[]byte{5, 0, 0, 0}, "ECMA-167 4/14.16.1.2"},
	}
	for _, tt := range bad {
		_, err := ParsePathname(tt.b)
		wantCorrupt(t, err, tt.section)
	}
}
