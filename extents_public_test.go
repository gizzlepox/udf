package udf

import (
	"bytes"
	"io"
	"testing"

	"github.com/gizzlepox/udf/internal/udftest"
)

// The recorded pieces, read straight from the image with the gaps zero, are the file data.
func TestFile_Extents(t *testing.T) {
	f, im, _ := buildFS(t, udftest.Spec{Root: syntheticTree()})
	for _, name := range []string{"a/x.bin", "sparse.bin", "aed.bin", "empty.txt"} {
		file, err := f.OpenFile(name)
		if err != nil {
			t.Fatal(err)
		}
		extents, ok := file.Extents()
		if !ok {
			t.Fatalf("%s: no extents", name)
		}
		want, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(want))
		for _, x := range extents {
			if _, err := im.ReadAt(got[x.Offset:x.Offset+x.Length], x.Position); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: data at the extents differs from the file data", name)
		}
	}
	embedded, err := f.OpenFile("embedded.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := embedded.Extents(); ok {
		t.Error("embedded data has no position of its own")
	}
}
