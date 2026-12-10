// Package skelgen builds skeleton images from real disc images and records
// what 7-Zip, a reader written independently of this module, reports for
// them. It shares no code with the decoders: it knows descriptor tags, FID
// lengths and Space Bitmap lengths, nothing of the volume layout.
package skelgen

import (
	"encoding/binary"

	"github.com/gizzlepox/udf/internal/crc"
	"github.com/gizzlepox/udf/internal/skel"
)

// Class is what a sector becomes in a skeleton.
type Class uint8

// Sector classes.
const (
	Zero   Class = iota // all zero bytes
	Stored              // kept as recorded
	Stamp               // file content, replaced by a stamp
)

const (
	tagFID       = 257 // File Identifier Descriptor (ECMA-167 4/14.4)
	tagSBD       = 264 // Space Bitmap Descriptor (ECMA-167 4/14.12)
	fidHeader    = 38  // FID bytes before Implementation Use (4/14.4)
	lowSectors   = 256 // sectors 0 to 256 are stored when not zero
	maxBitmapSec = 4096
)

// tagChecksum is the sum modulo 256 of tag bytes 0 to 3 and 5 to 15
// (ECMA-167 3/7.2.3).
func tagChecksum(b []byte) byte {
	var sum byte
	for i := range 16 {
		if i != 4 {
			sum += b[i]
		}
	}
	return sum
}

// validTag reports whether b starts with a descriptor tag (ECMA-167 3/7.2,
// 4/7.2): valid checksum, reserved byte 0, identifier 1 to 9 or 256 to 266,
// version 2 or 3, CRC length at most 2032 and a valid CRC over it. The
// location is not checked: the generator does not know the partitions.
func validTag(b []byte) bool {
	if len(b) < 16 || tagChecksum(b) != b[4] || b[5] != 0 {
		return false
	}
	id := binary.LittleEndian.Uint16(b)
	if (id < 1 || id > 9) && (id < 256 || id > 266) {
		return false
	}
	if v := binary.LittleEndian.Uint16(b[2:]); v != 2 && v != 3 {
		return false
	}
	n := int(binary.LittleEndian.Uint16(b[10:]))
	if n > skel.SectorSize-16 || 16+n > len(b) {
		return false
	}
	return crc.Checksum(b[16:16+n]) == binary.LittleEndian.Uint16(b[8:])
}

// fidTag reports whether b starts with a tag of a FID with a valid checksum;
// used inside a chain, where the CRC may cover bytes beyond b.
func fidTag(b []byte) bool {
	return len(b) >= 16 && tagChecksum(b) == b[4] && b[5] == 0 &&
		binary.LittleEndian.Uint16(b) == tagFID
}

// fidLen is the padded length of the FID at b (ECMA-167 4/14.4: 38 + L_IU +
// L_FI, padded to a multiple of 4). b holds at least fidHeader bytes.
func fidLen(b []byte) int {
	return (fidHeader + int(binary.LittleEndian.Uint16(b[36:])) + int(b[19]) + 3) &^ 3
}

func isZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// classifier decides the class of each sector in order. It keeps the state
// of a FID chain or bitmap that continues into the following sectors.
type classifier struct {
	maxFollow int
	force     int  // following sectors still to store
	walk      bool // the forced sectors continue a FID chain
	carry     int  // bytes of the next sector that belong to the current FID
	followed  int  // sectors stored so far for the current chain
	tags      map[uint16]int
}

// next classifies sector s with contents sec; following holds the next
// sector or is nil at the end of the image.
func (c *classifier) next(s uint64, sec, following []byte) Class {
	if s <= lowSectors {
		if isZero(sec) {
			return Zero
		}
		if validTag(sec) {
			c.tags[binary.LittleEndian.Uint16(sec)]++
		}
		return Stored
	}
	if c.force > 0 {
		c.force--
		if c.walk {
			if c.carry >= skel.SectorSize {
				c.carry -= skel.SectorSize
				c.force = 1
			} else {
				c.walkFIDs(sec, following, c.carry)
			}
			c.followed++
			if c.followed >= c.maxFollow {
				c.force = 0
			}
		}
		return Stored
	}
	if isZero(sec) {
		return Zero
	}
	if !validTag(sec) {
		return Stamp
	}
	id := binary.LittleEndian.Uint16(sec)
	c.tags[id]++
	switch id {
	case tagFID:
		c.followed = 0
		c.walkFIDs(sec, following, 0)
	case tagSBD:
		// Number of Bytes in Bitmap at 20, bitmap from 24 (4/14.12).
		total := 24 + int(binary.LittleEndian.Uint32(sec[20:]))
		c.force = min((total-1)/skel.SectorSize, maxBitmapSec)
		c.walk = false
	}
	return Stored
}

// walkFIDs follows the FID chain of sec from off and sets the state for a
// chain that runs past the sector end.
func (c *classifier) walkFIDs(sec, following []byte, off int) {
	c.force, c.walk, c.carry = 0, false, 0
	for off < skel.SectorSize {
		hdr := sec[off:]
		if len(hdr) < fidHeader {
			if following == nil {
				return
			}
			hdr = append(append([]byte(nil), hdr...), following[:fidHeader]...)
		}
		if !fidTag(hdr) {
			return
		}
		off += fidLen(hdr)
	}
	if off > skel.SectorSize && c.followed < c.maxFollow {
		c.force, c.walk, c.carry = 1, true, off-skel.SectorSize
	}
}

// NormalizeFIDCRCLength walks the FID chain at the start of b and sets every
// FID's Descriptor CRC Length to its padded length minus 16, recomputing the
// Descriptor CRC and the Tag Checksum (tag bytes 4 and 8 to 11 only). It
// returns the end of the chain and the number of FIDs changed. Used on a copy
// of an image whose writer recorded unpadded lengths, which 7-Zip refuses.
func NormalizeFIDCRCLength(b []byte) (end, changed int) {
	off := 0
	for off+fidHeader <= len(b) && fidTag(b[off:]) {
		n := fidLen(b[off:])
		if off+n > len(b) {
			break
		}
		f := b[off : off+n]
		if int(binary.LittleEndian.Uint16(f[10:])) != n-16 {
			binary.LittleEndian.PutUint16(f[10:], uint16(n-16))
			binary.LittleEndian.PutUint16(f[8:], crc.Checksum(f[16:]))
			f[4] = tagChecksum(f)
			changed++
		}
		off += n
	}
	return off, changed
}
