package udftest

import (
	"time"
	"unicode/utf16"

	"github.com/gizzlepox/udf/internal/crc"
)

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
	TagTD   uint16 = 8   // Terminating Descriptor (3/10.9, 4/14.2)
	TagLVID uint16 = 9   // Logical Volume Integrity Descriptor (3/10.10)
	TagFSD  uint16 = 256 // File Set Descriptor (4/14.1)
	TagFID  uint16 = 257 // File Identifier Descriptor (4/14.4)
	TagAED  uint16 = 258 // Allocation Extent Descriptor (4/14.5)
	TagIE   uint16 = 259 // Indirect Entry (4/14.7)
	TagTE   uint16 = 260 // Terminal Entry (4/14.8)
	TagFE   uint16 = 261 // File Entry (4/14.9)
	TagEFE  uint16 = 266 // Extended File Entry (4/14.17)
)

// tagChecksum is the Tag Checksum: the sum modulo 256 of tag bytes 0 to 3
// and 5 to 15 (ECMA-167 3/7.2.3).
func tagChecksum(tag []byte) uint8 {
	var s uint8
	for i := range tagSize {
		if i != 4 {
			s += tag[i]
		}
	}
	return s
}

// Tag fills the 16 tag bytes at the start of desc (ECMA-167 3/7.2, 4/7.2):
// identifier, version, Tag Serial Number 0, the CRC over the crcLength
// bytes after the tag, crcLength, location, and last the checksum.
func Tag(id, version uint16, location uint32, desc []byte, crcLength int) {
	t := desc[:tagSize]
	clear(t)
	le.PutUint16(t[0:], id)
	le.PutUint16(t[2:], version)
	le.PutUint16(t[8:], crc.Checksum(desc[tagSize:tagSize+crcLength]))
	le.PutUint16(t[10:], uint16(crcLength))
	le.PutUint32(t[12:], location)
	t[4] = tagChecksum(t)
}

// Timestamp encodes t as a timestamp (ECMA-167 1/7.3; UDF 2.50 2.1.4):
// type 1 (local time) and the time zone offset tzMinutes, with the fields
// holding the wall time at that offset. tzMinutes -2047 records "no time
// zone specified" with the UTC wall time. The zero time encodes as all
// zero bytes ("not specified").
func Timestamp(t time.Time, tzMinutes int) [12]byte {
	var b [12]byte
	if t.IsZero() {
		return b
	}
	if tzMinutes == -2047 {
		t = t.UTC()
	} else {
		t = t.In(time.FixedZone("", tzMinutes*60))
	}
	le.PutUint16(b[0:], 1<<12|uint16(tzMinutes)&0xFFF)
	le.PutUint16(b[2:], uint16(t.Year()))
	b[4] = byte(t.Month())
	b[5] = byte(t.Day())
	b[6] = byte(t.Hour())
	b[7] = byte(t.Minute())
	b[8] = byte(t.Second())
	us := t.Nanosecond() / 1000
	b[9] = byte(us / 10000)
	b[10] = byte(us / 100 % 100)
	b[11] = byte(us % 100)
	return b
}

// CS0 encodes s as OSTA Compressed Unicode d-characters (UDF 2.50 2.1.1):
// the Compression ID followed by one byte per character (ID 8) or the UTF-16
// code units in big-endian order (ID 16). id 0 picks 8 when every character
// is at most U+00FF, else 16. With ID 8 a character above U+00FF is
// recorded as its low byte; tests needing invalid names use raw bytes.
func CS0(s string, id uint8) []byte {
	if id == 0 {
		id = 8
		for _, r := range s {
			if r > 0xFF {
				id = 16
				break
			}
		}
	}
	out := []byte{id}
	if id == 8 {
		for _, r := range s {
			out = append(out, byte(r))
		}
		return out
	}
	for _, u := range utf16.Encode([]rune(s)) {
		out = append(out, byte(u>>8), byte(u))
	}
	return out
}

// DString encodes s as a dstring of size bytes (ECMA-167 1/7.2.12; UDF 2.50
// 2.1.3): CS0 characters from the first byte, the number of bytes used in
// the last byte, the empty string as all zero bytes. Characters that do not
// fit are dropped.
func DString(s string, size int, id uint8) []byte {
	b := make([]byte, size)
	if s == "" {
		return b
	}
	c := CS0(s, id)
	unit := 1
	if c[0] == 16 {
		unit = 2
	}
	for len(c) > size-1 {
		c = c[:len(c)-unit]
	}
	// Do not leave half of a surrogate pair.
	if unit == 2 && len(c) >= 3 {
		if hi := uint16(c[len(c)-2])<<8 | uint16(c[len(c)-1]); hi >= 0xD800 && hi < 0xDC00 {
			c = c[:len(c)-2]
		}
	}
	copy(b, c)
	b[size-1] = byte(len(c))
	return b
}

// adLength is the Extent Length field of an allocation descriptor: the type
// in the two most significant bits, the length in the other 30 bits
// (ECMA-167 4/14.14.1.1).
func adLength(length uint32, typ uint8) uint32 {
	return uint32(typ)<<30 | length&0x3FFFFFFF
}

// ShortAD encodes a short_ad (ECMA-167 4/14.14.1).
func ShortAD(length uint32, typ uint8, pos uint32) []byte {
	b := make([]byte, 8)
	le.PutUint32(b[0:], adLength(length, typ))
	le.PutUint32(b[4:], pos)
	return b
}

// LongAD encodes a long_ad (ECMA-167 4/14.14.2) with a zero Implementation
// Use field.
func LongAD(length uint32, typ uint8, block uint32, part uint16) []byte {
	b := make([]byte, 16)
	le.PutUint32(b[0:], adLength(length, typ))
	le.PutUint32(b[4:], block)
	le.PutUint16(b[8:], part)
	return b
}

// ExtAD encodes an ext_ad (ECMA-167 4/14.14.3).
func ExtAD(length, recorded, info uint32, typ uint8, block uint32, part uint16) []byte {
	b := make([]byte, 20)
	le.PutUint32(b[0:], adLength(length, typ))
	le.PutUint32(b[4:], recorded&0x3FFFFFFF)
	le.PutUint32(b[8:], info)
	le.PutUint32(b[12:], block)
	le.PutUint16(b[16:], part)
	return b
}

// extentAD encodes an extent_ad (ECMA-167 3/7.1).
func extentAD(length, location uint32) []byte {
	b := make([]byte, 8)
	le.PutUint32(b[0:], length)
	le.PutUint32(b[4:], location)
	return b
}

// EntityID encodes a regid (ECMA-167 1/7.4; UDF 2.50 2.1.5) with Flags 0,
// the identifier bytes NUL padded to 23 and the suffix NUL padded to 8.
func EntityID(id string, suffix []byte) []byte {
	b := make([]byte, 32)
	copy(b[1:24], id)
	copy(b[24:], suffix)
	return b
}

// DomainSuffix is the Domain Identifier Suffix (UDF 2.50 2.1.5.3): UDF
// revision and Domain Flags.
func DomainSuffix(rev uint16, flags uint8) []byte {
	return []byte{byte(rev), byte(rev >> 8), flags, 0, 0, 0, 0, 0}
}

// UDFSuffix is the UDF Identifier Suffix (UDF 2.50 2.1.5.3): UDF revision,
// OS Class 0 and OS Identifier 0 (undefined, UDF 2.50 6.3).
func UDFSuffix(rev uint16) []byte {
	return []byte{byte(rev), byte(rev >> 8), 0, 0, 0, 0, 0, 0}
}

// charspecCS0 is the OSTA CS0 charspec (ECMA-167 1/7.2.1; UDF 2.50 2.1.2).
func charspecCS0() []byte {
	b := make([]byte, 64)
	copy(b[1:], "OSTA Compressed Unicode")
	return b
}
