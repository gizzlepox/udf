package desc

import (
	"errors"
	"testing"

	"github.com/gizzlepox/udf/internal/crc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// fixChecksum recomputes the Tag Checksum of the tag at b[0] (3/7.2.3).
func fixChecksum(b []byte) {
	var sum byte
	for i := range 16 {
		if i != 4 {
			sum += b[i]
		}
	}
	b[4] = sum
}

// seal writes a tag at b[0] with the given identifier, version 3, serial 1,
// location and CRC length, the CRC over crcLen bytes after the tag, and the
// checksum.
func seal(b []byte, id uint16, loc uint32, crcLen int) {
	le.PutUint16(b[0:], id)
	le.PutUint16(b[2:], 3)
	b[5] = 0
	le.PutUint16(b[6:], 1)
	le.PutUint16(b[8:], crc.Checksum(b[16:16+crcLen]))
	le.PutUint16(b[10:], uint16(crcLen))
	le.PutUint32(b[12:], loc)
	fixChecksum(b)
}

// sealFull seals b as a descriptor whose CRC covers all of b after the tag.
func sealFull(b []byte, id uint16, loc uint32) {
	seal(b, id, loc, len(b)-16)
}

// wantCorrupt fails unless err is a *udferr.CorruptError with the section.
func wantCorrupt(t *testing.T, err error, section string) {
	t.Helper()
	var ce *udferr.CorruptError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *CorruptError (%s)", err, section)
	}
	if ce.Section != section {
		t.Fatalf("Section = %q, want %q (err %v)", ce.Section, section, err)
	}
	if ce.Offset != -1 {
		t.Fatalf("Offset = %d, want -1", ce.Offset)
	}
	if !errors.Is(err, udferr.ErrCorrupt) {
		t.Fatalf("err does not match ErrCorrupt: %v", err)
	}
}

// filled returns n bytes with a non-zero pattern, so a CRC over them is
// meaningful.
func filled(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + 3)
	}
	return b
}

func TestParseTag_Checksum(t *testing.T) {
	b := filled(512)
	seal(b, TagPVD, 20, 496)
	tag, err := ParseTag(b)
	if err != nil {
		t.Fatal(err)
	}
	want := Tag{ID: 1, Version: 3, Checksum: b[4], Serial: 1, CRC: le.Uint16(b[8:]), CRCLength: 496, Location: 20}
	if tag != want {
		t.Fatalf("tag = %+v, want %+v", tag, want)
	}

	b[4]++
	_, err = ParseTag(b)
	wantCorrupt(t, err, "ECMA-167 3/7.2.3")

	_, err = ParseTag(b[:15])
	wantCorrupt(t, err, "ECMA-167 3/7.2")
}

func TestCheck_Valid(t *testing.T) {
	b := filled(2048)
	seal(b, TagFE, 7, 200)
	tag, err := Check(b, TagFE, 7)
	if err != nil {
		t.Fatal(err)
	}
	if tag.ID != TagFE || tag.Location != 7 || tag.CRCLength != 200 {
		t.Fatalf("tag = %+v", tag)
	}
}

func TestCheck_TooShort(t *testing.T) {
	_, err := Check(make([]byte, 15), TagPVD, 0)
	wantCorrupt(t, err, "ECMA-167 3/7.2")
	_, err = Check(make([]byte, 15), TagFID, 0)
	wantCorrupt(t, err, "ECMA-167 4/7.2")
}

func TestCheck_BadChecksum(t *testing.T) {
	b := filled(512)
	sealFull(b, TagFSD, 0)
	b[4] ^= 0xFF
	_, err := Check(b, TagFSD, 0)
	wantCorrupt(t, err, "ECMA-167 4/7.2.3")
}

func TestCheck_CRCOverRecordedLength(t *testing.T) {
	// winiso FIDs: the CRC length leaves out the padding (design 3.3 quirk 1).
	b := filled(40)
	seal(b, TagFID, 3, 21)
	if _, err := Check(b, TagFID, 3); err != nil {
		t.Fatalf("CRC length shorter than the descriptor rejected: %v", err)
	}
}

func TestCheck_CRCLengthBeyondAvailable(t *testing.T) {
	b := filled(64)
	seal(b, TagFID, 3, 48)
	if _, err := Check(b, TagFID, 3); err != nil {
		t.Fatal(err)
	}
	_, err := Check(b[:63], TagFID, 3)
	wantCorrupt(t, err, "ECMA-167 4/7.2.6")

	p := filled(512)
	seal(p, TagPVD, 16, 496)
	_, err = Check(p[:500], TagPVD, 16)
	wantCorrupt(t, err, "ECMA-167 3/7.2.6")
}

func TestCheck_CRCMismatch(t *testing.T) {
	b := filled(512)
	sealFull(b, TagLVD, 33)
	b[300] ^= 1
	_, err := Check(b, TagLVD, 33)
	wantCorrupt(t, err, "ECMA-167 3/7.2.6")
}

func TestCheck_CRCLengthZero(t *testing.T) {
	b := filled(512)
	seal(b, TagTD, 40, 0)
	if le.Uint16(b[8:]) != 0 {
		t.Fatal("CRC of no bytes is not 0")
	}
	if _, err := Check(b, TagTD, 40); err != nil {
		t.Fatalf("CRC length 0 with CRC 0 rejected: %v", err)
	}
	le.PutUint16(b[8:], 0x1234)
	fixChecksum(b)
	_, err := Check(b, TagTD, 40)
	wantCorrupt(t, err, "ECMA-167 3/7.2.6")
}

func TestCheck_Version2And3(t *testing.T) {
	for _, v := range []uint16{2, 3} {
		b := filled(512)
		sealFull(b, TagAVDP, 256)
		le.PutUint16(b[2:], v)
		fixChecksum(b)
		if _, err := Check(b, TagAVDP, 256); err != nil {
			t.Fatalf("version %d rejected: %v", v, err)
		}
	}
	for _, v := range []uint16{0, 1, 4} {
		b := filled(512)
		sealFull(b, TagAVDP, 256)
		le.PutUint16(b[2:], v)
		fixChecksum(b)
		_, err := Check(b, TagAVDP, 256)
		wantCorrupt(t, err, "ECMA-167 3/7.2.2")
	}
	b := filled(512)
	sealFull(b, TagEFE, 9)
	le.PutUint16(b[2:], 4)
	fixChecksum(b)
	_, err := Check(b, TagEFE, 9)
	wantCorrupt(t, err, "ECMA-167 4/7.2.2")
}

func TestCheck_WrongID(t *testing.T) {
	b := filled(512)
	sealFull(b, TagPVD, 32)
	_, err := Check(b, TagPD, 32)
	wantCorrupt(t, err, "ECMA-167 3/7.2.1")

	b = filled(512)
	sealFull(b, TagFE, 2)
	_, err = Check(b, TagEFE, 2)
	wantCorrupt(t, err, "ECMA-167 4/7.2.1")
}

func TestCheck_WrongLocation(t *testing.T) {
	b := filled(512)
	sealFull(b, TagPVD, 32)
	_, err := Check(b, TagPVD, 48)
	wantCorrupt(t, err, "ECMA-167 3/7.2.8")

	b = filled(512)
	sealFull(b, TagFSD, 0)
	_, err = Check(b, TagFSD, 288)
	wantCorrupt(t, err, "ECMA-167 4/7.2.8")
}

func TestCheck_ReservedAndSerialIgnored(t *testing.T) {
	b := filled(512)
	sealFull(b, TagLVID, 64)
	b[5] = 0xAA
	le.PutUint16(b[6:], 0xBEEF)
	fixChecksum(b)
	tag, err := Check(b, TagLVID, 64)
	if err != nil {
		t.Fatalf("reserved byte or serial number checked: %v", err)
	}
	if tag.Serial != 0xBEEF {
		t.Fatalf("Serial = %#x, want 0xbeef", tag.Serial)
	}
}

func TestCheck_Order(t *testing.T) {
	// A bad checksum is reported before a wrong identifier (design 6.1).
	b := filled(512)
	sealFull(b, TagPVD, 32)
	b[4]++
	_, err := Check(b, TagPD, 33)
	wantCorrupt(t, err, "ECMA-167 3/7.2.3")
}
