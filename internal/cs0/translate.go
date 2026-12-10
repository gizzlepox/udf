package cs0

import (
	"unicode/utf16"

	"github.com/gizzlepox/udf/internal/crc"
)

// Characters of the translation algorithm (UDF 2.50 6.7.2).
const (
	illegalCharMark = 0x005F // '_'
	crcMark         = 0x0023 // '#'
	period          = 0x002E // '.'
	extSize         = 5      // EXT_SIZE: longest file extension in units
)

// NameCRC is unicode_cksum of UDF 2.50 6.5 as used by UDF 2.50 6.7.2: the CRC
// (internal/crc) over the units, each recorded high byte first. The CRC is
// the same for an identifier recorded with Compression ID 8 or 16.
func NameCRC(units []uint16) uint16 {
	var c uint16
	for _, u := range units {
		c = crc.Update(c, []byte{byte(u >> 8), byte(u)})
	}
	return c
}

// FileName returns the io/fs name for the File Identifier b of a FID
// (UDF 2.50 2.3.4.6, 4.2.2.1).
//
// If the decoded identifier is a valid io/fs path element and every unit is
// printable, it is returned with translated false (4.2.2.1.5 step 2).
// Otherwise the UNIX translation of UDF 2.50 4.2.2.1.5 is applied as coded in
// 6.7.2 (UDFTransName) with MAXLEN unlimited, since io/fs has no length limit
// (step 4 never applies):
//
//   - Each run of illegal or non-printable units becomes one '_' (step 3).
//     Illegal units are those of the UNIX IsIllegal of 6.7.2: U+0000 and '/'.
//     Non-printable units are an unpaired surrogate, U+FEFF and U+FFFE (the
//     byte-order marks that 2.1.1 excludes from OSTA CS0).
//   - '#' and the 4 upper-case hex digits of NameCRC of the original units
//     follow the file name (step 5).
//   - A file extension, the units after the last '.' when there are 1 to 5
//     of them (4.2.2.1 Definitions; a trailing '.' is not an extension), is
//     translated by the same run rule and kept after the CRC, preceded by
//     '.'.
//
// The whole names "." and "..", and an identifier without units, are not
// valid path elements; they are treated as consisting of illegal units only
// and give '_', '#' and the CRC. Identifiers with Compression ID 254 or 255
// (deleted FIDs, UDF 2.50 2.3.4.2) are translated like 8 and 16; callers
// skip deleted FIDs. Errors are those of Units.
func FileName(b []byte) (name string, translated bool, err error) {
	units, _, err := Units(b)
	if err != nil {
		return "", false, err
	}
	if len(units) == 0 || isDotName(units) {
		return string(utf16.Decode(appendCRC([]uint16{illegalCharMark}, units))), true, nil
	}
	bad := badUnits(units)
	if !anyTrue(bad) {
		return string(utf16.Decode(units)), false, nil
	}
	return string(utf16.Decode(transName(units, bad))), true, nil
}

// transName is UDFTransName of UDF 2.50 6.7.2 with MAXLEN unlimited, for a
// name that needs the CRC.
func transName(units []uint16, bad []bool) []uint16 {
	n := len(units)
	out := make([]uint16, 0, n+1+4)
	hasExt := false
	extIndex, newExtIndex := 0, 0
	for i := 0; i < n; i++ {
		cur := units[i]
		if bad[i] {
			cur = illegalCharMark
			for i+1 < n && bad[i+1] {
				i++
			}
		}
		// Record the position of the extension. A later period overrides
		// an earlier one; a trailing period clears it.
		if cur == period && n-i-1 <= extSize {
			if i == n-1 {
				hasExt = false
			} else {
				hasExt = true
				extIndex, newExtIndex = i, len(out)
			}
		}
		out = append(out, cur)
	}
	if !hasExt {
		return appendCRC(out, units)
	}
	ext := collapse(units[extIndex+1:], bad[extIndex+1:])
	out = appendCRC(out[:newExtIndex], units)
	out = append(out, period)
	return append(out, ext...)
}

// collapse replaces each run of bad units by one '_' (UDF 2.50 6.7.2, the
// extension loop of UDFTransName, bounded by the extension's own length).
func collapse(units []uint16, bad []bool) []uint16 {
	out := make([]uint16, 0, len(units))
	for i := 0; i < len(units); i++ {
		cur := units[i]
		if bad[i] {
			cur = illegalCharMark
			for i+1 < len(units) && bad[i+1] {
				i++
			}
		}
		out = append(out, cur)
	}
	return out
}

// appendCRC appends '#' and the 4 upper-case hex digits of NameCRC(units)
// (UDF 2.50 6.7.2).
func appendCRC(out, units []uint16) []uint16 {
	const hexChar = "0123456789ABCDEF"
	c := NameCRC(units)
	return append(out, crcMark,
		uint16(hexChar[c>>12&0xF]), uint16(hexChar[c>>8&0xF]),
		uint16(hexChar[c>>4&0xF]), uint16(hexChar[c&0xF]))
}

// badUnits reports for each unit whether it is illegal or not printable for
// the UNIX translation (UDF 2.50 6.7.2 IsIllegal and UnicodeIsPrint): U+0000,
// '/', U+FEFF, U+FFFE, and surrogates that are not part of a high-low pair.
func badUnits(units []uint16) []bool {
	bad := make([]bool, len(units))
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case u == 0x0000 || u == '/' || u == 0xFEFF || u == 0xFFFE:
			bad[i] = true
		case isHigh(u) && i+1 < len(units) && isLow(units[i+1]):
			i++ // a valid pair: both units are printable
		case isHigh(u) || isLow(u):
			bad[i] = true
		}
	}
	return bad
}

func isHigh(u uint16) bool { return u >= 0xD800 && u <= 0xDBFF }
func isLow(u uint16) bool  { return u >= 0xDC00 && u <= 0xDFFF }

// isDotName reports whether units spell "." or "..".
func isDotName(units []uint16) bool {
	switch len(units) {
	case 1:
		return units[0] == period
	case 2:
		return units[0] == period && units[1] == period
	default:
		return false
	}
}

func anyTrue(v []bool) bool {
	for _, b := range v {
		if b {
			return true
		}
	}
	return false
}
