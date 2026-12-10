package desc

import (
	"testing"
	"time"
)

func timestampBytes(typ uint16, tz int, year int16, mo, d, h, mi, s, cs, hus, us uint8) []byte {
	b := make([]byte, 12)
	le.PutUint16(b[0:], typ<<12|uint16(tz)&0x0FFF)
	le.PutUint16(b[2:], uint16(year))
	b[4], b[5], b[6], b[7], b[8], b[9], b[10], b[11] = mo, d, h, mi, s, cs, hus, us
	return b
}

func TestParseTimestamp_Fields(t *testing.T) {
	ts := ParseTimestamp(timestampBytes(1, -300, 2024, 2, 29, 23, 58, 59, 12, 34, 56))
	want := Timestamp{
		TypeAndTimezone: 1<<12 | uint16(0x1000-300), Year: 2024, Month: 2, Day: 29,
		Hour: 23, Minute: 58, Second: 59, Centiseconds: 12, HundredsOfMicroseconds: 34, Microseconds: 56,
	}
	if ts != want {
		t.Fatalf("ParseTimestamp = %+v, want %+v", ts, want)
	}
}

func TestTimestamp_Table(t *testing.T) {
	utc := func(y int, mo time.Month, d, h, mi, s, ns int) time.Time {
		return time.Date(y, mo, d, h, mi, s, ns, time.UTC)
	}
	tests := []struct {
		name string
		b    []byte
		want time.Time
		ok   bool
	}{
		{"type 1 +60", timestampBytes(1, 60, 2010, 5, 1, 12, 30, 0, 0, 0, 0), utc(2010, 5, 1, 11, 30, 0, 0), true},
		{"type 1 -300", timestampBytes(1, -300, 2010, 12, 31, 22, 0, 0, 0, 0, 0), utc(2011, 1, 1, 3, 0, 0, 0), true},
		{"type 1 +1440", timestampBytes(1, 1440, 2010, 5, 2, 0, 0, 0, 0, 0, 0), utc(2010, 5, 1, 0, 0, 0, 0), true},
		{"type 1 -1440", timestampBytes(1, -1440, 2010, 5, 1, 0, 0, 0, 0, 0, 0), utc(2010, 5, 2, 0, 0, 0, 0), true},
		{"type 1 -2047 as UTC", timestampBytes(1, -2047, 2005, 11, 3, 9, 8, 7, 0, 0, 0), utc(2005, 11, 3, 9, 8, 7, 0), true},
		{"type 1 offset 1441", timestampBytes(1, 1441, 2010, 5, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"type 1 offset -2000", timestampBytes(1, -2000, 2010, 5, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"type 0", timestampBytes(0, 0, 1999, 12, 31, 23, 59, 59, 0, 0, 0), utc(1999, 12, 31, 23, 59, 59, 0), true},
		{"type 2", timestampBytes(2, 0, 2000, 1, 1, 0, 0, 0, 0, 0, 0), utc(2000, 1, 1, 0, 0, 0, 0), true},
		{"type 2 leap second", timestampBytes(2, 0, 2016, 12, 31, 23, 59, 60, 0, 0, 0), utc(2017, 1, 1, 0, 0, 0, 0), true},
		{"type 1 second 60", timestampBytes(1, 0, 2016, 12, 31, 23, 59, 60, 0, 0, 0), time.Time{}, false},
		{"type 3 invalid", timestampBytes(3, 0, 2000, 1, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"type 15 invalid", timestampBytes(15, 0, 2000, 1, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"month 13 invalid", timestampBytes(1, 0, 2000, 13, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"month 0 invalid", timestampBytes(1, 0, 2000, 0, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"day 32 invalid", timestampBytes(1, 0, 2000, 1, 32, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"hour 24 invalid", timestampBytes(1, 0, 2000, 1, 1, 24, 0, 0, 0, 0, 0), time.Time{}, false},
		{"minute 60 invalid", timestampBytes(1, 0, 2000, 1, 1, 0, 60, 0, 0, 0, 0), time.Time{}, false},
		{"year 0 invalid", timestampBytes(1, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"year 10000 invalid", timestampBytes(1, 0, 10000, 1, 1, 0, 0, 0, 0, 0, 0), time.Time{}, false},
		{"year 9999", timestampBytes(0, 0, 9999, 12, 31, 0, 0, 0, 0, 0, 0), utc(9999, 12, 31, 0, 0, 0, 0), true},
		{"all zero not specified", make([]byte, 12), time.Time{}, false},
		{"sub-second fields", timestampBytes(0, 0, 2020, 6, 15, 1, 2, 3, 45, 67, 89), utc(2020, 6, 15, 1, 2, 3, 450_000_000+6_700_000+89_000), true},
		{"centiseconds 100 invalid", timestampBytes(0, 0, 2020, 6, 15, 1, 2, 3, 100, 0, 0), time.Time{}, false},
		{"hundreds of us 100 invalid", timestampBytes(0, 0, 2020, 6, 15, 1, 2, 3, 0, 100, 0), time.Time{}, false},
		{"microseconds 100 invalid", timestampBytes(0, 0, 2020, 6, 15, 1, 2, 3, 0, 0, 100), time.Time{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseTimestamp(tt.b).Time()
			if ok != tt.ok || !got.Equal(tt.want) {
				t.Fatalf("Time() = %v, %v; want %v, %v", got, ok, tt.want, tt.ok)
			}
			if ok && got.Location() != time.UTC {
				t.Fatalf("location = %v, want UTC", got.Location())
			}
		})
	}
}

func entityIDBytes(flags uint8, id string, suffix ...byte) []byte {
	b := make([]byte, 32)
	b[0] = flags
	copy(b[1:24], id)
	copy(b[24:], suffix)
	return b
}

func TestEntityID_IsAndRevision(t *testing.T) {
	e := ParseEntityID(entityIDBytes(0, "*OSTA UDF Compliant", 0x50, 0x02, 0x03))
	if !e.Is("*OSTA UDF Compliant") {
		t.Fatal(`Is("*OSTA UDF Compliant") = false`)
	}
	if e.Is("*OSTA UDF") || e.Is("*OSTA UDF Compliant!") || e.Is("") {
		t.Fatal("Is matched a prefix or a longer identifier")
	}
	if got := e.String(); got != "*OSTA UDF Compliant" {
		t.Fatalf("String() = %q", got)
	}
	if got := e.UDFRevision(); got != 0x0250 {
		t.Fatalf("UDFRevision() = %#04x, want 0x0250", got)
	}
	if got := e.DomainFlags(); got != 3 {
		t.Fatalf("DomainFlags() = %d, want 3", got)
	}

	full := ParseEntityID(entityIDBytes(2, "ABCDEFGHIJKLMNOPQRSTUVW"))
	if full.Flags != 2 || !full.Is("ABCDEFGHIJKLMNOPQRSTUVW") || full.String() != "ABCDEFGHIJKLMNOPQRSTUVW" {
		t.Fatalf("23-byte identifier: %+v", full)
	}
	if full.Is("ABCDEFGHIJKLMNOPQRSTUVWX") {
		t.Fatal("Is matched an identifier longer than the field")
	}
	if !ParseEntityID(make([]byte, 32)).Is("") {
		t.Fatal(`all-zero identifier: Is("") = false`)
	}
}

func TestCharspec_IsOSTACS0(t *testing.T) {
	b := make([]byte, 64)
	copy(b[1:], "OSTA Compressed Unicode")
	if c := ParseCharspec(b); !c.IsOSTACS0() || c.Type != 0 {
		t.Fatalf("OSTA CS0 charspec not recognised: %+v", c)
	}
	b[0] = 1
	if ParseCharspec(b).IsOSTACS0() {
		t.Fatal("type 1 accepted")
	}
	b[0] = 0
	b[40] = 'x'
	if ParseCharspec(b).IsOSTACS0() {
		t.Fatal("non-zero remainder accepted")
	}
}

func TestParseExtentADAndLBAddr(t *testing.T) {
	b := []byte{0x00, 0x80, 0x00, 0x00, 0x20, 0x00, 0x00, 0x00, 0x05, 0x00}
	if got := ParseExtentAD(b); got != (ExtentAD{Length: 0x8000, Location: 32}) {
		t.Fatalf("ParseExtentAD = %+v", got)
	}
	if got := ParseLBAddr(b[4:]); got != (LBAddr{Block: 32, Partition: 5}) {
		t.Fatalf("ParseLBAddr = %+v", got)
	}
}
