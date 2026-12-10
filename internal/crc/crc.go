// Package crc computes the CRC of descriptor tags: CRC-ITU-T with the
// polynomial x^16 + x^12 + x^5 + 1 (ITU-T V.41), initial value 0, most
// significant bit first, no final XOR (ECMA-167 3/7.2.6 and 4/7.2.6;
// UDF 2.50 6.5).
package crc

// poly is the generator polynomial x^16 + x^12 + x^5 + 1 without the x^16
// term (octal 010041 in UDF 2.50 6.5).
const poly = 0x1021

// table is crc_table of UDF 2.50 6.5, built like the table generator program
// listed there.
var table [256]uint16

func init() {
	for n := range table {
		c := uint16(n) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ poly
			} else {
				c <<= 1
			}
		}
		table[n] = c
	}
}

// Checksum returns the CRC of b (cksum of UDF 2.50 6.5). The CRC of no bytes
// is 0.
func Checksum(b []byte) uint16 {
	return Update(0, b)
}

// Update continues a CRC: it returns the CRC of the bytes already covered by
// crc followed by b, so Update(Update(0, x), y) equals Checksum of x then y.
func Update(crc uint16, b []byte) uint16 {
	for _, v := range b {
		crc = table[byte(crc>>8)^v] ^ crc<<8
	}
	return crc
}
