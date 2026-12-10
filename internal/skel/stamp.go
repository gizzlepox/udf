package skel

import "encoding/binary"

// Stamp fills dst, which must hold SectorSize bytes, with the SplitMix64
// stream seeded by s: 256 little endian words. Stamped sectors of a skeleton
// carry their own sector number this way, so a read at the wrong offset is
// visible without any file content being kept.
func Stamp(s uint64, dst []byte) {
	x := s
	for i := range SectorSize / 8 {
		x += 0x9E3779B97F4A7C15
		z := x
		z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
		z = (z ^ z>>27) * 0x94D049BB133111EB
		z ^= z >> 31
		binary.LittleEndian.PutUint64(dst[8*i:], z)
	}
}
