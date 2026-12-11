// Command udfls lists and reads files in a UDF disc image.
package main

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/gizzlepox/udf"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("udfls", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	withHash := flags.Bool("sha256", false, "print SHA-256 for each file")
	catPath := flags.String("cat", "", "write one file to stdout")
	showInfo := flags.Bool("info", false, "print volume information")
	readRealTime := flags.Bool("real-time", false, "allow reading file type 249 data")
	if err := flags.Parse(args); err != nil {
		return usage(stderr, err)
	}
	pos := flags.Args()
	if len(pos) == 0 || (*catPath != "" && (*showInfo || *withHash || len(pos) != 1)) || (*showInfo && (*withHash || len(pos) != 1)) {
		return usage(stderr, errors.New("expected an image and compatible options"))
	}
	img, err := os.Open(pos[0])
	if err != nil {
		return fail(stderr, err)
	}
	defer img.Close()
	st, err := img.Stat()
	if err != nil {
		return fail(stderr, err)
	}
	var options []udf.Option
	if *readRealTime {
		options = append(options, udf.ReadRealTimeFiles())
	}
	volume, err := udf.Open(img, st.Size(), options...)
	if err != nil {
		return fail(stderr, err)
	}
	if *catPath != "" {
		f, err := volume.OpenFile(*catPath)
		if err != nil {
			return fail(stderr, err)
		}
		_, err = f.WriteTo(stdout)
		if err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	if *showInfo {
		i := volume.VolumeInfo()
		_, err = fmt.Fprintf(stdout, "VolumeID: %s\nVolumeSetID: %s\nLogicalVolumeID: %s\nRevision: %04X\nMinReadRevision: %04X\nRecordingTime: %s\nImplementationID: %s\nBlockSize: %d\n", i.VolumeID, i.VolumeSetID, i.LogicalVolumeID, i.Revision, i.MinReadRevision, i.RecordingTime.Format("2006-01-02T15:04:05Z"), i.ImplementationID, i.BlockSize)
		if err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	paths := pos[1:]
	if len(paths) == 0 {
		paths = []string{"."}
	}
	for _, root := range paths {
		err = fs.WalkDir(volume, root, func(name string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			label := name
			if info.IsDir() {
				label += "/"
			}
			switch {
			case info.IsDir() && *withHash:
				_, err = fmt.Fprintf(stdout, "%s\t-\t-\n", label)
			case info.IsDir():
				_, err = fmt.Fprintf(stdout, "%s\t-\n", label)
			case *withHash:
				f, e := volume.OpenFile(name)
				if e != nil {
					return e
				}
				h := sha256.New()
				_, e = f.WriteTo(h)
				if e != nil {
					return e
				}
				_, err = fmt.Fprintf(stdout, "%s\t%d\t%x\n", label, info.Size(), h.Sum(nil))
			default:
				_, err = fmt.Fprintf(stdout, "%s\t%d\n", label, info.Size())
			}
			return err
		})
		if err != nil {
			return fail(stderr, err)
		}
	}
	return 0
}

func usage(w io.Writer, err error) int {
	fmt.Fprintf(w, "udfls: %v\nusage: udfls [-sha256] [-info | -cat path] [-real-time] image [path ...]\n", err)
	return 2
}

func fail(w io.Writer, err error) int {
	fmt.Fprintf(w, "udfls: %s\n", strings.TrimSpace(err.Error()))
	return 1
}
