// Package cs0 decodes OSTA CS0 identifiers: OSTA Compressed Unicode
// (UDF 2.50 2.1.1), dstrings (ECMA-167 1/7.2.12; UDF 2.50 2.1.3) and the
// UNIX file identifier translation (UDF 2.50 4.2.2.1.5 and 6.7.2).
package cs0

import (
	"errors"
	"fmt"
	"unicode/utf16"
)

// ErrCompressionID reports a Compression ID other than 8, 16, 254 or 255
// (UDF 2.50 2.1.1).
var ErrCompressionID = errors.New("cs0: unsupported compression ID")

// ErrOddLength reports a Compression ID 16 or 255 identifier whose
// compressed bit stream is not a whole number of 16-bit d-characters
// (UDF 2.50 2.1.1).
var ErrOddLength = errors.New("cs0: 16-bit identifier with odd byte length")

// ErrDStringLength reports a dstring whose recorded length does not fit the
// field (ECMA-167 1/7.2.12; UDF 2.50 2.1.3).
var ErrDStringLength = errors.New("cs0: dstring length exceeds field")

// Compression IDs of OSTA Compressed Unicode (UDF 2.50 2.1.1).
const (
	compress8   = 8   // 8 bits per d-character
	compress16  = 16  // 16 bits per d-character, most significant byte first
	compress254 = 254 // deleted FID, compressed like 8 (UDF 2.50 2.3.4.2)
	compress255 = 255 // deleted FID, compressed like 16 (UDF 2.50 2.3.4.2)
)

// Units decodes OSTA Compressed Unicode d-characters (UDF 2.50 2.1.1): the
// first byte of b is the Compression ID, the rest the compressed bit stream.
// IDs 8 and 254 give one unit per byte, the byte being the value of the
// d-character (U+0000 to U+00FF; the bytes are never UTF-8). IDs 16 and 255
// give one unit per big-endian byte pair. IDs 254 and 255 are those of
// deleted FIDs (UDF 2.50 2.3.4.2); their units are returned as recorded and
// id tells the caller that the name counts as empty and unique. Empty input
// gives nil units, id 0 and a nil error; other IDs give ErrCompressionID and
// an odd 16-bit stream gives ErrOddLength.
func Units(b []byte) (units []uint16, id uint8, err error) {
	if len(b) == 0 {
		return nil, 0, nil
	}
	id, s := b[0], b[1:]
	switch id {
	case compress8, compress254:
		units = make([]uint16, len(s))
		for i, c := range s {
			units[i] = uint16(c)
		}
	case compress16, compress255:
		if len(s)%2 != 0 {
			return nil, id, fmt.Errorf("%w: %d bytes after compression ID %d", ErrOddLength, len(s), id)
		}
		units = make([]uint16, len(s)/2)
		for i := range units {
			units[i] = uint16(s[2*i])<<8 | uint16(s[2*i+1])
		}
	default:
		return nil, id, fmt.Errorf("%w: %d", ErrCompressionID, id)
	}
	return units, id, nil
}

// Decode returns the OSTA Compressed Unicode identifier b (UDF 2.50 2.1.1)
// as UTF-8. The units are decoded as UTF-16: valid surrogate pairs are
// combined and unpaired surrogates become U+FFFD.
func Decode(b []byte) (string, error) {
	units, _, err := Units(b)
	if err != nil {
		return "", err
	}
	return string(utf16.Decode(units)), nil
}

// DString decodes a dstring field (ECMA-167 1/7.2.12; UDF 2.50 2.1.3). The
// last byte of the field holds the number L of bytes used, the Compression ID
// included. L == 0 gives "" whatever the other bytes hold; L greater than
// len(field)-1, or a field without even the length byte, gives
// ErrDStringLength; otherwise the result is Decode(field[:L]).
func DString(field []byte) (string, error) {
	if len(field) == 0 {
		return "", fmt.Errorf("%w: empty field", ErrDStringLength)
	}
	n := int(field[len(field)-1])
	if n == 0 {
		return "", nil
	}
	if n > len(field)-1 {
		return "", fmt.Errorf("%w: length %d in a %d-byte field", ErrDStringLength, n, len(field))
	}
	return Decode(field[:n])
}
