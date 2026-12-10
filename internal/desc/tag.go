// Package desc decodes the descriptors of ECMA-167 3rd edition as restricted
// by the UDF specification. Every decoder is pure: it reads a byte slice and
// returns a value, without I/O. Verification errors are *udferr.CorruptError
// values with Offset -1 that name the clause they enforce; the caller adds
// the image offset.
package desc

import (
	"encoding/binary"
	"strconv"

	"github.com/gizzlepox/udf/internal/crc"
	"github.com/gizzlepox/udf/internal/udferr"
)

var le = binary.LittleEndian

// tagSize is the length of a descriptor tag (ECMA-167 figure 3/2, 4/2).
const tagSize = 16

// Tag identifiers (ECMA-167 3/7.2.1, 4/7.2.1).
const (
	TagPVD  uint16 = 1   // Primary Volume Descriptor (3/10.1)
	TagAVDP uint16 = 2   // Anchor Volume Descriptor Pointer (3/10.2)
	TagVDP  uint16 = 3   // Volume Descriptor Pointer (3/10.3)
	TagIUVD uint16 = 4   // Implementation Use Volume Descriptor (3/10.4)
	TagPD   uint16 = 5   // Partition Descriptor (3/10.5)
	TagLVD  uint16 = 6   // Logical Volume Descriptor (3/10.6)
	TagUSD  uint16 = 7   // Unallocated Space Descriptor (3/10.8)
	TagTD   uint16 = 8   // Terminating Descriptor (3/10.9 and 4/14.2)
	TagLVID uint16 = 9   // Logical Volume Integrity Descriptor (3/10.10)
	TagFSD  uint16 = 256 // File Set Descriptor (4/14.1)
	TagFID  uint16 = 257 // File Identifier Descriptor (4/14.4)
	TagAED  uint16 = 258 // Allocation Extent Descriptor (4/14.5)
	TagIE   uint16 = 259 // Indirect Entry (4/14.7)
	TagTE   uint16 = 260 // Terminal Entry (4/14.8)
	TagFE   uint16 = 261 // File Entry (4/14.9)
	TagEAHD uint16 = 262 // Extended Attribute Header Descriptor (4/14.10.1)
	TagUSE  uint16 = 263 // Unallocated Space Entry (4/14.11)
	TagSBD  uint16 = 264 // Space Bitmap Descriptor (4/14.12)
	TagPIE  uint16 = 265 // Partition Integrity Entry (4/14.13)
	TagEFE  uint16 = 266 // Extended File Entry (4/14.17)
)

// Tag is a descriptor tag (ECMA-167 3/7.2 and 4/7.2; UDF 2.50 2.2.1 and
// 2.3.1). The Reserved byte is not kept.
type Tag struct {
	ID        uint16 // Tag Identifier (7.2.1)
	Version   uint16 // Descriptor Version (7.2.2)
	Checksum  uint8  // Tag Checksum (7.2.3)
	Serial    uint16 // Tag Serial Number (7.2.5)
	CRC       uint16 // Descriptor CRC (7.2.6)
	CRCLength uint16 // Descriptor CRC Length (7.2.7)
	Location  uint32 // Tag Location (3/7.2.8, 4/7.2.8)
}

// ParseTag decodes the tag at b[0]. It requires len(b) >= 16 and a valid
// Tag Checksum (ECMA-167 3/7.2.3); it checks nothing else.
func ParseTag(b []byte) (Tag, error) {
	if len(b) < tagSize {
		return Tag{}, udferr.Corrupt("Descriptor Tag", "ECMA-167 3/7.2", "fewer than 16 bytes")
	}
	t := decodeTag(b)
	if sum := tagChecksum(b); sum != t.Checksum {
		return Tag{}, udferr.Corrupt("Descriptor Tag", "ECMA-167 3/7.2.3",
			"tag checksum "+strconv.Itoa(int(t.Checksum))+", computed "+strconv.Itoa(int(sum)))
	}
	return t, nil
}

// decodeTag reads the fields of the tag at b[0]; b holds at least 16 bytes.
func decodeTag(b []byte) Tag {
	return Tag{
		ID:        le.Uint16(b[0:]),
		Version:   le.Uint16(b[2:]),
		Checksum:  b[4],
		Serial:    le.Uint16(b[6:]),
		CRC:       le.Uint16(b[8:]),
		CRCLength: le.Uint16(b[10:]),
		Location:  le.Uint32(b[12:]),
	}
}

// tagChecksum is the sum modulo 256 of bytes 0 to 3 and 5 to 15 of the tag
// (ECMA-167 3/7.2.3, 4/7.2.3).
func tagChecksum(b []byte) uint8 {
	var sum uint8
	for i, v := range b[:tagSize] {
		if i != 4 {
			sum += v
		}
	}
	return sum
}

// part returns the ECMA-167 part that specifies descriptors with tag
// identifier id: 3 below 256, else 4 (3/7.2.1, 4/7.2.1).
func part(id uint16) string {
	if id < TagFSD {
		return "ECMA-167 3/"
	}
	return "ECMA-167 4/"
}

// DescriptorName returns the name of the descriptor with tag identifier id
// (ECMA-167 figures 3/3 and 4/3).
func DescriptorName(id uint16) string {
	switch id {
	case TagPVD:
		return "Primary Volume Descriptor"
	case TagAVDP:
		return "Anchor Volume Descriptor Pointer"
	case TagVDP:
		return "Volume Descriptor Pointer"
	case TagIUVD:
		return "Implementation Use Volume Descriptor"
	case TagPD:
		return "Partition Descriptor"
	case TagLVD:
		return "Logical Volume Descriptor"
	case TagUSD:
		return "Unallocated Space Descriptor"
	case TagTD:
		return "Terminating Descriptor"
	case TagLVID:
		return "Logical Volume Integrity Descriptor"
	case TagFSD:
		return "File Set Descriptor"
	case TagFID:
		return "File Identifier Descriptor"
	case TagAED:
		return "Allocation Extent Descriptor"
	case TagIE:
		return "Indirect Entry"
	case TagTE:
		return "Terminal Entry"
	case TagFE:
		return "File Entry"
	case TagEAHD:
		return "Extended Attribute Header Descriptor"
	case TagUSE:
		return "Unallocated Space Entry"
	case TagSBD:
		return "Space Bitmap Descriptor"
	case TagPIE:
		return "Partition Integrity Entry"
	case TagEFE:
		return "Extended File Entry"
	default:
		return "descriptor " + strconv.Itoa(int(id))
	}
}

// Check verifies the descriptor that starts at b[0] by the rules of design
// section 6.1, in order: at least 16 bytes; Tag Checksum (7.2.3); Tag
// Identifier equals wantID (7.2.1); Descriptor Version 2 or 3 (7.2.2);
// 16 + Descriptor CRC Length <= len(b) and the CRC over exactly that many
// bytes after the tag equals Descriptor CRC, which must be 0 when the length
// is 0 (7.2.6, 7.2.7); Tag Location equals wantLocation (3/7.2.8, 4/7.2.8).
// len(b) is the number of bytes available to the descriptor. The Reserved
// byte and the Tag Serial Number are not checked (UDF 2.50 2.2.1.1).
// Clauses are cited in Part 3 for tag identifiers below 256, else Part 4.
func Check(b []byte, wantID uint16, wantLocation uint32) (Tag, error) {
	name, p := DescriptorName(wantID), part(wantID)
	if len(b) < tagSize {
		return Tag{}, udferr.Corrupt(name, p+"7.2", "fewer than 16 bytes")
	}
	t := decodeTag(b)
	if sum := tagChecksum(b); sum != t.Checksum {
		return Tag{}, udferr.Corrupt(name, p+"7.2.3",
			"tag checksum "+strconv.Itoa(int(t.Checksum))+", computed "+strconv.Itoa(int(sum)))
	}
	if t.ID != wantID {
		return Tag{}, udferr.Corrupt(name, p+"7.2.1",
			"tag identifier "+strconv.Itoa(int(t.ID))+", want "+strconv.Itoa(int(wantID)))
	}
	if t.Version != 2 && t.Version != 3 {
		return Tag{}, udferr.Corrupt(name, p+"7.2.2",
			"descriptor version "+strconv.Itoa(int(t.Version))+", want 2 or 3")
	}
	if tagSize+int(t.CRCLength) > len(b) {
		return Tag{}, udferr.Corrupt(name, p+"7.2.6",
			"descriptor CRC length "+strconv.Itoa(int(t.CRCLength))+" exceeds the "+
				strconv.Itoa(len(b)-tagSize)+" bytes after the tag")
	}
	if c := crc.Checksum(b[tagSize : tagSize+int(t.CRCLength)]); c != t.CRC {
		return Tag{}, udferr.Corrupt(name, p+"7.2.6",
			"descriptor CRC "+strconv.Itoa(int(t.CRC))+", computed "+strconv.Itoa(int(c))+
				" over "+strconv.Itoa(int(t.CRCLength))+" bytes")
	}
	if t.Location != wantLocation {
		return Tag{}, udferr.Corrupt(name, p+"7.2.8",
			"tag location "+strconv.FormatUint(uint64(t.Location), 10)+", want "+
				strconv.FormatUint(uint64(wantLocation), 10))
	}
	return t, nil
}
