package udf_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"log"

	"github.com/gizzlepox/udf"
	"github.com/gizzlepox/udf/internal/udftest"
)

// exampleImage returns the bytes of a small UDF 2.50 image. A real program
// reads a disc image instead, for example with os.Open.
func exampleImage() []byte {
	im, _, err := udftest.Build(udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.Dir{Name: "BDMV", Children: []udftest.Node{
			udftest.File{Name: "index.bdmv", Data: []byte("INDX0200")},
			udftest.Dir{Name: "STREAM", Children: []udftest.Node{
				udftest.File{Name: "00000.m2ts", Size: 3 * 2048, Pattern: func(off int64) byte { return byte(off) }},
			}},
		}},
		udftest.Dir{Name: "CERTIFICATE"},
	}}})
	if err != nil {
		log.Fatal(err)
	}
	b := make([]byte, im.Size())
	if _, err := im.ReadAt(b, 0); err != nil {
		log.Fatal(err)
	}
	return b
}

func Example() {
	img := exampleImage()
	fsys, err := udf.Open(bytes.NewReader(img), int64(len(img)))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("volume %q, UDF %x\n", fsys.VolumeID(), fsys.Revision())
	err = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			fmt.Printf("%s/\n", path)
			return nil
		}
		fmt.Printf("%s %d\n", path, info.Size())
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	// Output:
	// volume "UDFTEST", UDF 250
	// ./
	// BDMV/
	// BDMV/STREAM/
	// BDMV/STREAM/00000.m2ts 6144
	// BDMV/index.bdmv 8
	// CERTIFICATE/
}

func ExampleFS_OpenFile() {
	img := exampleImage()
	fsys, err := udf.Open(bytes.NewReader(img), int64(len(img)))
	if err != nil {
		log.Fatal(err)
	}
	f, err := fsys.OpenFile("BDMV/STREAM/00000.m2ts")
	if err != nil {
		log.Fatal(err)
	}
	// ReadAt reads at any offset and is safe for concurrent use.
	p := make([]byte, 4)
	_, err = f.ReadAt(p, 2048+254)
	f.Close()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("% x\n", p)
	// Output:
	// fe ff 00 01
}
