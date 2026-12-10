package cs0

import (
	"errors"
	"testing"
)

// pjwCRC is NameCRC of the units of "pjw", that is CRC over the bytes
// 00 70 00 6A 00 77, worked by hand with crc_table of UDF 2.50 6.5 and the
// step crc = table[(crc>>8 ^ byte) & 0xFF] ^ (crc << 8):
//
//	crc 0000, byte 00: index 00, table 0000, crc<<8 0000, crc 0000
//	crc 0000, byte 70: index 70, table 7E97, crc<<8 0000, crc 7E97
//	crc 7E97, byte 00: index 7E, table 9F59, crc<<8 9700, crc 0859
//	crc 0859, byte 6A: index 62, table 4CE4, crc<<8 5900, crc 15E4
//	crc 15E4, byte 00: index 15, table 4294, crc<<8 E400, crc A694
//	crc A694, byte 77: index D1, table DB5C, crc<<8 9400, crc 4F5C
const pjwCRC = 0x4F5C

func TestNameCRC_Vector(t *testing.T) {
	units, _, err := Units(id8("pjw"))
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if got := NameCRC(units); got != pjwCRC {
		t.Errorf("NameCRC = %#04x, want %#04x", got, pjwCRC)
	}
	// The same units recorded with ID 16 give the same CRC.
	units, _, err = Units(id16('p', 'j', 'w'))
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if got := NameCRC(units); got != pjwCRC {
		t.Errorf("NameCRC (ID 16) = %#04x, want %#04x", got, pjwCRC)
	}
	if got := NameCRC(nil); got != 0 {
		t.Errorf("NameCRC(nil) = %#04x, want 0", got)
	}
}

// The CRC values in the expected names below were computed with an
// independent bitwise CRC-ITU-T over the units as big-endian byte pairs.

type nameCase struct {
	name string
	in   []byte
	want string
	tr   bool
}

func runNameCases(t *testing.T, tests []nameCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, tr, err := FileName(tt.in)
			if err != nil {
				t.Fatalf("FileName: %v", err)
			}
			if got != tt.want || tr != tt.tr {
				t.Errorf("FileName = %q, %v; want %q, %v", got, tr, tt.want, tt.tr)
			}
		})
	}
}

func TestFileName_Valid(t *testing.T) {
	runNameCases(t, []nameCase{
		{"ascii", id8("hello.txt"), "hello.txt", false},
		{"latin1", id8("café"), "café", false},
		{"id16", id16('K', 'o'), "Ko", false},
		{"surrogate pair", id16('a', 0xD83D, 0xDE00), "a\U0001F600", false},
		{"dot prefix", id8(".hidden"), ".hidden", false},
		{"three dots", id8("..."), "...", false},
		{"backslash and colon", id8(`a\b:c`), `a\b:c`, false},
		{"trailing dot", id8("a."), "a.", false},
	})
}

func TestFileName_Slash(t *testing.T) {
	runNameCases(t, []nameCase{
		{"a/b.txt", id8("a/b.txt"), "a_b#AA94.txt", true},
		{"slash run", id8("a//b"), "a_b#8025", true},
	})
}

func TestFileName_NulRun(t *testing.T) {
	runNameCases(t, []nameCase{
		{"two NULs", id8("a\x00\x00b"), "a_b#479F", true},
		{"NUL run in extension", id8("a.\x00\x00b"), "a#039C._b", true},
	})
}

func TestFileName_DotNames(t *testing.T) {
	runNameCases(t, []nameCase{
		{"dot", id8("."), "_#C5AC", true},
		{"two dots", id8(".."), "_#586B", true},
		{"dot id16", id16('.'), "_#C5AC", true},
		{"empty", []byte{8}, "_#0000", true},
	})
}

func TestFileName_LongExtension(t *testing.T) {
	runNameCases(t, []nameCase{
		{"six units", id8("a/b.abcdef"), "a_b.abcdef#6AED", true},
		{"five units", id8("a/b.abcde"), "a_b#DE05.abcde", true},
	})
}

func TestFileName_TrailingDot(t *testing.T) {
	runNameCases(t, []nameCase{
		{"trailing dot", id8("a/b."), "a_b.#5691", true},
		{"earlier dot then trailing dot", id8("a/b.c."), "a_b.c.#1A3C", true},
	})
}

func TestFileName_Unpaired(t *testing.T) {
	runNameCases(t, []nameCase{
		{"lone high", id16('A', 0xD800, 'B'), "A_B#FE7F", true},
		{"trailing high", id16('a', 0xD83D), "a_#D72B", true},
		{"BOM", id16(0xFEFF, 'x'), "_x#0DEB", true},
		{"reversed BOM", id16(0xFFFE), "_#0D2E", true},
		{"lone low in extension", id16('a', '.', 'b', 0xDC00), "a#6926.b_", true},
	})
}

func TestFileName_Errors(t *testing.T) {
	if _, _, err := FileName([]byte{9, 'a'}); !errors.Is(err, ErrCompressionID) {
		t.Errorf("err = %v, want ErrCompressionID", err)
	}
	if _, _, err := FileName([]byte{16, 0, 'a', 0}); !errors.Is(err, ErrOddLength) {
		t.Errorf("err = %v, want ErrOddLength", err)
	}
}
