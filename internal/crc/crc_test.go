package crc

import "testing"

func TestChecksum_StandardVector(t *testing.T) {
	// ECMA-167 3/7.2.6 Note 4 and the MAIN program of UDF 2.50 6.5.
	if got := Checksum([]byte{0x70, 0x6A, 0x77}); got != 0x3299 {
		t.Fatalf("Checksum(70 6A 77) = %#04x, want 0x3299", got)
	}
}

func TestChecksum_CheckValue(t *testing.T) {
	// Check value of CRC-16 with polynomial 0x1021, initial 0, no reflection,
	// no final XOR.
	if got := Checksum([]byte("123456789")); got != 0x31C3 {
		t.Fatalf("Checksum(\"123456789\") = %#04x, want 0x31c3", got)
	}
}

func TestChecksum_Empty(t *testing.T) {
	if got := Checksum(nil); got != 0 {
		t.Fatalf("Checksum(nil) = %#04x, want 0", got)
	}
	if got := Checksum([]byte{}); got != 0 {
		t.Fatalf("Checksum([]byte{}) = %#04x, want 0", got)
	}
}

func TestUpdate_Split(t *testing.T) {
	data := []byte("The quick brown fox jumps over the lazy dog")
	want := Checksum(data)
	for i := 0; i <= len(data); i++ {
		if got := Update(Update(0, data[:i]), data[i:]); got != want {
			t.Fatalf("split at %d: %#04x, want %#04x", i, got, want)
		}
	}
}

func TestTable_MatchesGenerator(t *testing.T) {
	// First and last rows of the crc_table listing in UDF 2.50 6.5.
	first := [8]uint16{0x0000, 0x1021, 0x2042, 0x3063, 0x4084, 0x50A5, 0x60C6, 0x70E7}
	last := [8]uint16{0x6E17, 0x7E36, 0x4E55, 0x5E74, 0x2E93, 0x3EB2, 0x0ED1, 0x1EF0}
	for i := range 8 {
		if table[i] != first[i] {
			t.Errorf("table[%d] = %#04x, want %#04x", i, table[i], first[i])
		}
		if table[248+i] != last[i] {
			t.Errorf("table[%d] = %#04x, want %#04x", 248+i, table[248+i], last[i])
		}
	}
}
