package cs0

import (
	"io/fs"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzDecode(f *testing.F) {
	for _, seed := range [][]byte{
		nil,
		{8},
		{8, 'a', 'b', 'c'},
		{8, 0xe9, 0xff},
		{16, 0, 'a', 0, 'b'},
		{16, 0xD8, 0x3D, 0xDE, 0x00},
		{16, 0xDE, 0x00, 0xD8, 0x3D},
		{16, 0},
		{254, '/', 0, '.'},
		{255, 0xDC, 0x00},
		{7, 'x'},
		{'a', 'b', 'c', 3},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		units, _, uerr := Units(data)
		_ = NameCRC(units)
		s, err := Decode(data)
		if (err == nil) != (uerr == nil) {
			t.Fatalf("Decode(%x) error %v, Units error %v", data, err, uerr)
		}
		if err == nil && !utf8.ValidString(s) {
			t.Fatalf("Decode(%x) = %q, not valid UTF-8", data, s)
		}
		if d, err := DString(data); err == nil && !utf8.ValidString(d) {
			t.Fatalf("DString(%x) = %q, not valid UTF-8", data, d)
		}
	})
}

func FuzzFileName(f *testing.F) {
	for _, seed := range [][]byte{
		nil,
		{8},
		{8, '.'},
		{8, '.', '.'},
		{8, 'a', '/', 'b'},
		{8, 'a', 0, 'b', '.', 't', 'x', 't'},
		{8, 'n', 'a', 'm', 'e', '.', 'l', 'o', 'n', 'g', 'e', 'x', 't'},
		{16, 0, '.', 0, '.'},
		{16, 0xD8, 0x3D, 0xDE, 0x00},
		{16, 0xD8, 0x00},
		{16, 0xFE, 0xFF, 0, 'a'},
		{254, 'f', 'i', 'l', 'e', '.', 't', 'x', 't'},
		{255, 0xFE, 0xFF, 0, '/'},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		name, translated, err := FileName(data)
		if err != nil {
			return
		}
		if !fs.ValidPath(name) || name == "." || strings.Contains(name, "/") || !utf8.ValidString(name) {
			t.Fatalf("FileName(%x) = %q, not a valid fs path element", data, name)
		}
		if !translated {
			if s, err := Decode(data); err != nil || s != name {
				t.Fatalf("FileName(%x) = %q untranslated, Decode = %q, %v", data, name, s, err)
			}
		}
		if again, tr, _ := FileName(data); again != name || tr != translated {
			t.Fatalf("FileName(%x) not deterministic: %q, %q", data, name, again)
		}
	})
}
