package desc

import "testing"

func vsdBytes(typ uint8, id string, version uint8) []byte {
	b := make([]byte, 2048)
	b[0] = typ
	copy(b[1:6], id)
	b[6] = version
	return b
}

func TestParseVSD_Identifiers(t *testing.T) {
	for _, id := range []string{"BEA01", "BOOT2", "CD001", "CDW02", "NSR02", "NSR03", "TEA01"} {
		v, ok := ParseVSD(vsdBytes(0, id, 1))
		if !ok || v != (VSD{Type: 0, ID: id, Version: 1}) {
			t.Fatalf("ParseVSD(%s) = %+v, %v", id, v, ok)
		}
	}
	// The second CD001 of a bridge volume has type 255 (a Volume Descriptor
	// Set Terminator of ECMA-119).
	if v, ok := ParseVSD(vsdBytes(255, "CD001", 1)); !ok || v.Type != 255 {
		t.Fatalf("CD001 type 255: %+v, %v", v, ok)
	}
	for _, id := range []string{"NSR01", "BEA02", "cd001", "\x00\x00\x00\x00\x00", "TEA0"} {
		if v, ok := ParseVSD(vsdBytes(0, id, 1)); ok {
			t.Fatalf("ParseVSD(%q) accepted: %+v", id, v)
		}
	}
	if _, ok := ParseVSD([]byte{0, 'B', 'E', 'A', '0', '1'}); ok {
		t.Fatal("6-byte input accepted")
	}
}
