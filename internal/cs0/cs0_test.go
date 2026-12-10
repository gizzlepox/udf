package cs0

import (
	"errors"
	"slices"
	"testing"
)

// id8 encodes s, which must be Latin-1 only, with compression ID 8.
func id8(s string) []byte {
	b := []byte{8}
	for _, r := range s {
		b = append(b, byte(r))
	}
	return b
}

// id16 encodes units with compression ID 16 (big-endian pairs).
func id16(units ...uint16) []byte {
	b := []byte{16}
	for _, u := range units {
		b = append(b, byte(u>>8), byte(u))
	}
	return b
}

func TestUnits_ID8_Latin1(t *testing.T) {
	b := []byte{0x08, 0x56, 0x49, 0xC4}
	units, id, err := Units(b)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if id != 8 {
		t.Errorf("id = %d, want 8", id)
	}
	if want := []uint16{0x56, 0x49, 0xC4}; !slices.Equal(units, want) {
		t.Errorf("units = %#04x, want %#04x", units, want)
	}
	s, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	// 0xC4 is U+00C4, never the raw byte 0xC4 (which is not valid UTF-8).
	if s != "VIÄ" {
		t.Errorf("Decode = %q, want %q", s, "VIÄ")
	}
}

func TestUnits_ID16(t *testing.T) {
	b := []byte{0x10, 0x00, 0x4B, 0x00, 0x6F}
	units, id, err := Units(b)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if id != 16 {
		t.Errorf("id = %d, want 16", id)
	}
	if want := []uint16{0x4B, 0x6F}; !slices.Equal(units, want) {
		t.Errorf("units = %#04x, want %#04x", units, want)
	}
	s, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if s != "Ko" {
		t.Errorf("Decode = %q, want %q", s, "Ko")
	}
}

func TestUnits_Empty(t *testing.T) {
	units, id, err := Units(nil)
	if units != nil || id != 0 || err != nil {
		t.Fatalf("Units(nil) = %v, %d, %v; want nil, 0, nil", units, id, err)
	}
	units, id, err = Units([]byte{16})
	if len(units) != 0 || id != 16 || err != nil {
		t.Fatalf("Units(10) = %v, %d, %v; want no units, 16, nil", units, id, err)
	}
}

func TestDecode_SurrogatePair(t *testing.T) {
	s, err := Decode([]byte{0x10, 0xD8, 0x3D, 0xDE, 0x00})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if s != "\U0001F600" {
		t.Errorf("Decode = %q, want %q", s, "\U0001F600")
	}
}

func TestDecode_UnpairedSurrogate(t *testing.T) {
	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{"high then ASCII", id16(0xD83D, 0x0041), "�A"},
		{"lone low", id16(0x0041, 0xDE00), "A�"},
		{"trailing high", id16(0x0041, 0xD83D), "A�"},
		{"low then high", id16(0xDE00, 0xD83D), "��"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Decode(tt.in)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if s != tt.want {
				t.Errorf("Decode = %q, want %q", s, tt.want)
			}
		})
	}
}

func TestUnits_BadID(t *testing.T) {
	for _, id := range []byte{0, 7, 9, 17, 253} {
		_, _, err := Units([]byte{id, 0x41, 0x42})
		if !errors.Is(err, ErrCompressionID) {
			t.Errorf("id %d: err = %v, want ErrCompressionID", id, err)
		}
		if _, err := Decode([]byte{id, 0x41}); !errors.Is(err, ErrCompressionID) {
			t.Errorf("Decode id %d: err = %v, want ErrCompressionID", id, err)
		}
	}
}

func TestUnits_OddLength(t *testing.T) {
	for _, b := range [][]byte{{16, 0x00}, {16, 0x00, 0x41, 0x00}, {255, 0x00, 0x41, 0x42}} {
		if _, _, err := Units(b); !errors.Is(err, ErrOddLength) {
			t.Errorf("Units(% x): err = %v, want ErrOddLength", b, err)
		}
	}
}

func TestUnits_Deleted254And255(t *testing.T) {
	// UDF 2.50 2.3.4.2: a deleted FID rewrites ID 8 to 254 and 16 to 255 and
	// leaves the remaining bytes unchanged.
	units, id, err := Units([]byte{254, 0x61, 0xE9})
	if err != nil || id != 254 || !slices.Equal(units, []uint16{0x61, 0xE9}) {
		t.Errorf("Units(254) = %#04x, %d, %v; want [0x61 0xe9], 254, nil", units, id, err)
	}
	units, id, err = Units([]byte{255, 0x00, 0x61, 0x01, 0x00})
	if err != nil || id != 255 || !slices.Equal(units, []uint16{0x61, 0x100}) {
		t.Errorf("Units(255) = %#04x, %d, %v; want [0x61 0x100], 255, nil", units, id, err)
	}
}

func TestDString_Lengths(t *testing.T) {
	quirk := make([]byte, 32)
	quirk[0] = 16
	for i := 1; i < 31; i += 2 {
		quirk[i+1] = 'A'
	}
	quirk[31] = 37 // design 3.3 quirk 3: 18 UTF-16 characters in a 32-byte field

	tests := []struct {
		name    string
		field   []byte
		want    string
		wantErr error
	}{
		{"all zero", make([]byte, 32), "", nil},
		{"length zero, garbage before", []byte{8, 'A', 'B', 0}, "", nil},
		{"short", []byte{8, 'A', 'B', 0, 0, 3}, "AB", nil},
		{"exact fit", []byte{8, 'A', 'B', 'C', 4}, "ABC", nil},
		{"exact fit 16", []byte{16, 0, 'A', 0, 'B', 5}, "AB", nil},
		{"one over", []byte{8, 'A', 'B', 'C', 5}, "", ErrDStringLength},
		{"quirk 3", quirk, "", ErrDStringLength},
		{"bad id", []byte{3, 'A', 0, 2}, "", ErrCompressionID},
		{"empty field", nil, "", ErrDStringLength},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DString(tt.field)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("DString = %q, want %q", got, tt.want)
			}
		})
	}
}
