package desc

import (
	"reflect"
	"testing"
)

func shortADBytes(typ ExtentType, length, pos uint32) []byte {
	b := make([]byte, 8)
	le.PutUint32(b[0:], uint32(typ)<<30|length)
	le.PutUint32(b[4:], pos)
	return b
}

func longADBytes(typ ExtentType, length, block uint32, part uint16, impl ...byte) []byte {
	b := make([]byte, 16)
	le.PutUint32(b[0:], uint32(typ)<<30|length)
	le.PutUint32(b[4:], block)
	le.PutUint16(b[8:], part)
	copy(b[10:], impl)
	return b
}

func extADBytes(typ ExtentType, length, recorded, info, block uint32, part uint16) []byte {
	b := make([]byte, 20)
	le.PutUint32(b[0:], uint32(typ)<<30|length)
	le.PutUint32(b[4:], recorded)
	le.PutUint32(b[8:], info)
	le.PutUint32(b[12:], block)
	le.PutUint16(b[16:], part)
	return b
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func TestParseSingleADs(t *testing.T) {
	if got := ParseShortAD(shortADBytes(AllocatedNotRecorded, 0x3FFFFFFF, 77)); got != (ShortAD{Length: 0x3FFFFFFF, Type: 1, Position: 77}) {
		t.Fatalf("ParseShortAD = %+v", got)
	}
	got := ParseLongAD(longADBytes(NotAllocated, 2048, 5, 1, 1, 0, 0xAA, 0xBB, 0xCC, 0xDD))
	want := LongAD{Length: 2048, Type: 2, Location: LBAddr{5, 1}, ImplUse: [6]byte{1, 0, 0xAA, 0xBB, 0xCC, 0xDD}}
	if got != want {
		t.Fatalf("ParseLongAD = %+v", got)
	}
	e := extADBytes(Recorded, 4096, 0xC0000800, 4000, 9, 2)
	if got := ParseExtAD(e); got != (ExtAD{Length: 4096, Type: 0, Recorded: 2048, Info: 4000, Location: LBAddr{9, 2}}) {
		t.Fatalf("ParseExtAD = %+v (reserved bits of Recorded Length must be masked)", got)
	}
}

func TestParseADs_Forms(t *testing.T) {
	short := cat(shortADBytes(Recorded, 1<<30-2048, 10), shortADBytes(NotAllocated, 4096, 0), shortADBytes(Recorded, 100, 20))
	ads, done, err := ParseADs(short, FormShort)
	if err != nil || done {
		t.Fatalf("short: done %v err %v", done, err)
	}
	wantShort := []AD{
		{Type: Recorded, Length: 1<<30 - 2048, Block: 10, Recorded: 1<<30 - 2048, Info: 1<<30 - 2048},
		{Type: NotAllocated, Length: 4096, Block: 0, Recorded: 0, Info: 4096},
		{Type: Recorded, Length: 100, Block: 20, Recorded: 100, Info: 100},
	}
	if !reflect.DeepEqual(ads, wantShort) {
		t.Fatalf("short = %+v", ads)
	}

	long := cat(longADBytes(Recorded, 1<<30-2048, 300, 0), longADBytes(AllocatedNotRecorded, 2048, 400, 1))
	ads, _, err = ParseADs(long, FormLong)
	if err != nil {
		t.Fatal(err)
	}
	wantLong := []AD{
		{Type: Recorded, Length: 1<<30 - 2048, Block: 300, Partition: 0, HasPartition: true, Recorded: 1<<30 - 2048, Info: 1<<30 - 2048},
		{Type: AllocatedNotRecorded, Length: 2048, Block: 400, Partition: 1, HasPartition: true, Recorded: 0, Info: 2048},
	}
	if !reflect.DeepEqual(ads, wantLong) {
		t.Fatalf("long = %+v", ads)
	}

	ext := cat(extADBytes(Recorded, 8192, 2048, 8192, 50, 3), extADBytes(AllocatedNotRecorded, 2048, 512, 2048, 60, 3))
	ads, _, err = ParseADs(ext, FormExt)
	if err != nil {
		t.Fatal(err)
	}
	wantExt := []AD{
		{Type: Recorded, Length: 8192, Block: 50, Partition: 3, HasPartition: true, Recorded: 2048, Info: 8192},
		{Type: AllocatedNotRecorded, Length: 2048, Block: 60, Partition: 3, HasPartition: true, Recorded: 0, Info: 2048},
	}
	if !reflect.DeepEqual(ads, wantExt) {
		t.Fatalf("ext = %+v", ads)
	}
}

func TestParseADs_StopsAtZeroLength(t *testing.T) {
	b := cat(shortADBytes(Recorded, 2048, 1), make([]byte, 8), []byte{1, 2, 3, 4, 5, 6, 7, 8, 9})
	ads, done, err := ParseADs(b, FormShort)
	if err != nil || !done || len(ads) != 1 {
		t.Fatalf("ads %+v done %v err %v", ads, done, err)
	}
	ads, done, err = ParseADs(make([]byte, 16), FormLong)
	if err != nil || !done || len(ads) != 0 {
		t.Fatalf("leading zero: ads %+v done %v err %v", ads, done, err)
	}
	ads, done, err = ParseADs(nil, FormLong)
	if err != nil || done || len(ads) != 0 {
		t.Fatalf("empty: ads %+v done %v err %v", ads, done, err)
	}
}

func TestParseADs_StopsAfterNextExtent(t *testing.T) {
	// A continuation descriptor ends the sequence in this field (4/12).
	b := cat(longADBytes(Recorded, 2048, 1, 0), longADBytes(NextExtent, 2048, 9, 1), []byte{0xFF, 0xFF})
	ads, done, err := ParseADs(b, FormLong)
	if err != nil || done || len(ads) != 2 || ads[1].Type != NextExtent || ads[1].Block != 9 {
		t.Fatalf("ads %+v done %v err %v", ads, done, err)
	}
}

func TestParseADs_ZeroLengthNonZeroType(t *testing.T) {
	_, _, err := ParseADs(cat(shortADBytes(Recorded, 2048, 1), shortADBytes(NotAllocated, 0, 0)), FormShort)
	wantCorrupt(t, err, "ECMA-167 4/14.14.1.1")
	_, _, err = ParseADs(longADBytes(NextExtent, 0, 0, 0), FormLong)
	wantCorrupt(t, err, "ECMA-167 4/14.14.1.1")
}

func TestParseADs_PartialDescriptor(t *testing.T) {
	_, _, err := ParseADs(cat(shortADBytes(Recorded, 2048, 1), []byte{1, 2, 3}), FormShort)
	wantCorrupt(t, err, "ECMA-167 4/14.14")
	_, _, err = ParseADs(make([]byte, 15), FormLong)
	wantCorrupt(t, err, "ECMA-167 4/14.14")
	_, _, err = ParseADs(cat(extADBytes(Recorded, 2048, 2048, 2048, 1, 0), make([]byte, 19)), FormExt)
	wantCorrupt(t, err, "ECMA-167 4/14.14")
}

func TestParseADs_ExtRecordedBeyondLength(t *testing.T) {
	_, _, err := ParseADs(extADBytes(Recorded, 2048, 4096, 2048, 1, 0), FormExt)
	wantCorrupt(t, err, "ECMA-167 4/14.14.3")
}

func TestParseADs_ExtInfoBeyondLength(t *testing.T) {
	// A compressed extent: 2048 bytes recorded hold 10000 bytes of
	// information (4/14.14.3.3, Note 46). It decodes; rejecting transformed
	// data is the ICB layer's decision.
	ads, _, err := ParseADs(extADBytes(Recorded, 2048, 2048, 10000, 1, 0), FormExt)
	if err != nil {
		t.Fatalf("Information Length above Extent Length rejected: %v", err)
	}
	want := []AD{{Type: Recorded, Length: 2048, Block: 1, HasPartition: true, Recorded: 2048, Info: 10000}}
	if !reflect.DeepEqual(ads, want) {
		t.Fatalf("ads = %+v, want %+v", ads, want)
	}
}

func TestParseADs_NextExtentRecorded(t *testing.T) {
	// A continuation extent holds recorded allocation descriptors.
	ads, _, err := ParseADs(shortADBytes(NextExtent, 2048, 9), FormShort)
	if err != nil {
		t.Fatal(err)
	}
	if ads[0].Recorded != 2048 || ads[0].Info != 2048 {
		t.Fatalf("ads = %+v", ads)
	}
}

func TestParseADs_BadForm(t *testing.T) {
	for _, f := range []int{FormEmbedded, 4, 7, -1} {
		_, _, err := ParseADs(make([]byte, 16), f)
		wantCorrupt(t, err, "ECMA-167 4/14.6.8")
	}
}
