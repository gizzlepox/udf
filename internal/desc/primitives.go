package desc

import (
	"bytes"
	"time"
)

// Charspec is a character set specification (ECMA-167 1/7.2.1; UDF 2.50
// 2.1.2).
type Charspec struct {
	Type uint8    // Character Set Type (1/7.2.1.1)
	Info [63]byte // Character Set Information
}

// ParseCharspec decodes the 64-byte charspec at b[0]. b must hold at least
// 64 bytes.
func ParseCharspec(b []byte) Charspec {
	c := Charspec{Type: b[0]}
	copy(c.Info[:], b[1:64])
	return c
}

// ostaCS0Info is the Character Set Information of the OSTA CS0 charspec
// (UDF 2.50 2.1.2).
const ostaCS0Info = "OSTA Compressed Unicode"

// IsOSTACS0 reports whether c is the OSTA CS0 charspec: type 0 and the
// information "OSTA Compressed Unicode" followed by #00 bytes (UDF 2.50
// 2.1.2).
func (c Charspec) IsOSTACS0() bool {
	return c.Type == 0 && isPadded(c.Info[:], ostaCS0Info)
}

// isPadded reports whether field holds s followed by #00 bytes only.
func isPadded(field []byte, s string) bool {
	if len(s) > len(field) || string(field[:len(s)]) != s {
		return false
	}
	for _, v := range field[len(s):] {
		if v != 0 {
			return false
		}
	}
	return true
}

// Timestamp is a timestamp (ECMA-167 1/7.3; UDF 2.50 2.1.4).
type Timestamp struct {
	TypeAndTimezone        uint16 // type in bits 12 to 15, time zone in bits 0 to 11 (1/7.3.1)
	Year                   int16  // 1 to 9999 (1/7.3.2)
	Month                  uint8  // 1 to 12 (1/7.3.3)
	Day                    uint8  // 1 to 31 (1/7.3.4)
	Hour                   uint8  // 0 to 23 (1/7.3.5)
	Minute                 uint8  // 0 to 59 (1/7.3.6)
	Second                 uint8  // 0 to 59, or 60 for type 2 (1/7.3.7)
	Centiseconds           uint8  // 0 to 99 (1/7.3.8)
	HundredsOfMicroseconds uint8  // 0 to 99 (1/7.3.9)
	Microseconds           uint8  // 0 to 99 (1/7.3.10)
}

// ParseTimestamp decodes the 12-byte timestamp at b[0]. b must hold at least
// 12 bytes.
func ParseTimestamp(b []byte) Timestamp {
	return Timestamp{
		TypeAndTimezone:        le.Uint16(b[0:]),
		Year:                   int16(le.Uint16(b[2:])),
		Month:                  b[4],
		Day:                    b[5],
		Hour:                   b[6],
		Minute:                 b[7],
		Second:                 b[8],
		Centiseconds:           b[9],
		HundredsOfMicroseconds: b[10],
		Microseconds:           b[11],
	}
}

// Timestamp types (ECMA-167 1/7.3.1, figure 1/8) and the unspecified time
// zone (UDF 2.50 2.1.4.1).
const (
	tsUTC         = 0
	tsLocal       = 1
	tsAgreement   = 2
	tzUnspecified = -2047
	tzMax         = 1440
)

// Time converts t to a time in UTC (ECMA-167 1/7.3). Type 0 (UTC) and type 2
// (by agreement) are read as UTC. Type 1 (local time) has the time zone
// offset applied when it is in -1440 to 1440 minutes; the unspecified time
// zone -2047 is read as UTC (UDF 2.50 2.1.4.1 NOTE). Other types, other time
// zone values and fields out of the ranges of 1/7.3.2 to 1/7.3.10 give
// (time.Time{}, false); this includes the all-zero timestamp, which means
// "not specified" (1/7.3). 1/7.3.4 only limits Day to 1 to 31, so an
// impossible date such as 30 February is accepted and normalised by
// time.Date (to 1 or 2 March); so is second 60 of type 2.
func (t Timestamp) Time() (time.Time, bool) {
	typ := t.TypeAndTimezone >> 12
	// The time zone is a signed 12-bit number in two's complement form.
	tz := int(t.TypeAndTimezone & 0x0FFF)
	if tz >= 0x800 {
		tz -= 0x1000
	}
	maxSecond := uint8(59)
	offset := 0
	switch typ {
	case tsUTC:
	case tsAgreement:
		maxSecond = 60 // 1/7.3.7
	case tsLocal:
		switch {
		case tz == tzUnspecified:
		case tz >= -tzMax && tz <= tzMax:
			offset = tz
		default:
			return time.Time{}, false
		}
	default:
		return time.Time{}, false
	}
	if t.Year < 1 || t.Year > 9999 || t.Month < 1 || t.Month > 12 || t.Day < 1 || t.Day > 31 ||
		t.Hour > 23 || t.Minute > 59 || t.Second > maxSecond ||
		t.Centiseconds > 99 || t.HundredsOfMicroseconds > 99 || t.Microseconds > 99 {
		return time.Time{}, false
	}
	ns := int(t.Centiseconds)*10_000_000 + int(t.HundredsOfMicroseconds)*100_000 + int(t.Microseconds)*1_000
	local := time.Date(int(t.Year), time.Month(t.Month), int(t.Day), int(t.Hour), int(t.Minute), int(t.Second), ns, time.UTC)
	// The recorded time is offset minutes ahead of UTC (1/7.3.1).
	return local.Add(-time.Duration(offset) * time.Minute), true
}

// EntityID is a regid (ECMA-167 1/7.4; UDF 2.50 2.1.5).
type EntityID struct {
	Flags      uint8    // 1/7.4.1
	Identifier [23]byte // 1/7.4.2
	Suffix     [8]byte  // Identifier Suffix (UDF 2.50 2.1.5.3)
}

// ParseEntityID decodes the 32-byte regid at b[0]. b must hold at least 32
// bytes.
func ParseEntityID(b []byte) EntityID {
	e := EntityID{Flags: b[0]}
	copy(e.Identifier[:], b[1:24])
	copy(e.Suffix[:], b[24:32])
	return e
}

// Is reports whether the Identifier field equals id followed by #00 bytes
// (ECMA-167 1/7.4.2: unused bytes are #00).
func (e EntityID) Is(id string) bool {
	return isPadded(e.Identifier[:], id)
}

// String returns the Identifier field without its trailing #00 bytes.
func (e EntityID) String() string {
	return string(bytes.TrimRight(e.Identifier[:], "\x00"))
}

// UDFRevision returns the UDF Revision of a Domain or UDF Identifier Suffix:
// suffix bytes 0 and 1 as a Uint16, BCD, for example #0250 (UDF 2.50
// 2.1.5.3).
func (e EntityID) UDFRevision() uint16 {
	return le.Uint16(e.Suffix[0:])
}

// DomainFlags returns the Domain Flags of a Domain Identifier Suffix: suffix
// byte 2 (UDF 2.50 2.1.5.3).
func (e EntityID) DomainFlags() uint8 {
	return e.Suffix[2]
}

// ExtentAD is an extent_ad (ECMA-167 3/7.1).
type ExtentAD struct {
	Length   uint32 // Extent Length in bytes (3/7.1.1)
	Location uint32 // Extent Location, a logical sector number (3/7.1.2)
}

// ParseExtentAD decodes the 8-byte extent_ad at b[0]. b must hold at least 8
// bytes.
func ParseExtentAD(b []byte) ExtentAD {
	return ExtentAD{Length: le.Uint32(b[0:]), Location: le.Uint32(b[4:])}
}

// LBAddr is an lb_addr (ECMA-167 4/7.1).
type LBAddr struct {
	Block     uint32 // Logical Block Number (4/7.1.1)
	Partition uint16 // Partition Reference Number (4/7.1.2)
}

// ParseLBAddr decodes the 6-byte lb_addr at b[0]. b must hold at least 6
// bytes.
func ParseLBAddr(b []byte) LBAddr {
	return LBAddr{Block: le.Uint32(b[0:]), Partition: le.Uint16(b[4:])} //nolint:gosec // G602 false positive: every caller passes at least 6 bytes (the ext_ad caller passes 8)
}
