// Command udfskel generates the skeleton fixtures and their 7-Zip listings
// from real disc images (design 11.1). It opens the images read-only and
// writes only below -out and -tmp.
//
//	udfskel -images <dir> [-out testdata] [-7z 7z] [-tmp dir]
//	udfskel -src <image> -name <fixture> [-out testdata] [-7z 7z] [-tmp dir]
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/skelgen"
)

// fixture is one entry of the built-in table: the image file name, and the
// file and directory counts of the survey (design 3.2; directories include
// the root).
type fixture struct {
	name       string
	image      string
	files      int
	dirs       int
	normalized bool // 7-Zip refuses the image until FID CRC lengths are normalised
}

var fixtures = []fixture{
	{"dvd102_apple", "DIE_ZERTANZTEN_SCHUHE.iso", 16, 3, false},
	{"dvd102_vso", "DIE_GAENSEHIRTIN_AM_BRUNNEN.iso", 14, 3, false},
	{"bd250_imgburn", "rotkpchen62-bluray-wdc.iso", 124, 19, false},
	{"bd250_winiso", "ifpd-koenigdrosselbart-bluray.iso", 101, 18, true},
}

// maxFixture is the largest accepted .skel.gz.
const maxFixture = 4 << 20

func main() {
	src := flag.String("src", "", "image to convert")
	name := flag.String("name", "", "fixture name for -src")
	images := flag.String("images", "", "directory searched recursively for the built-in images")
	out := flag.String("out", "testdata", "output directory (fixtures/ and expected/ below it)")
	sevenZip := flag.String("7z", "7z", "7-Zip executable")
	tmp := flag.String("tmp", os.TempDir(), "directory for materialised images")
	flag.Parse()

	var jobs []job
	switch {
	case *src != "" && *name != "" && *images == "":
		f := fixture{name: *name, image: filepath.Base(*src)}
		if i := slices.IndexFunc(fixtures, func(x fixture) bool { return x.name == *name }); i >= 0 {
			f = fixtures[i]
		}
		jobs = append(jobs, job{f, *src})
	case *images != "" && *src == "" && *name == "":
		found, err := find(*images)
		if err != nil {
			fail(err)
		}
		for _, f := range fixtures {
			p, ok := found[f.image]
			if !ok {
				fail(fmt.Errorf("%s not found below %s", f.image, *images))
			}
			jobs = append(jobs, job{f, p})
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
	ok := true
	for _, j := range jobs {
		if err := j.run(context.Background(), *out, *sevenZip, *tmp); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", j.f.name, err)
			ok = false
		}
	}
	if !ok {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "udfskel:", err)
	os.Exit(1)
}

// find maps the base names of the files below dir to their paths.
func find(dir string) (map[string]string, error) {
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			m[d.Name()] = p
		}
		return nil
	})
	return m, err
}

type job struct {
	f    fixture
	path string
}

func (j job) run(ctx context.Context, out, sevenZip, tmp string) error {
	f, err := os.Open(j.path) // read-only
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	start := time.Now()
	last := start
	im, stats, err := skelgen.Build(f, st.Size(), skelgen.Options{
		MaxFollow: 64, ChunkSize: 8 << 20,
		Progress: func(done, total int64) {
			if time.Since(last) > 30*time.Second {
				last = time.Now()
				fmt.Printf("%s: %d of %d MiB read\n", j.f.name, done>>20, total>>20)
			}
		},
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s: size %d, stored %d, stamped %d (%d runs), zero %d sectors; descriptors %v; %s\n",
		j.f.name, im.Size, stats.Stored, stats.Stamped, len(im.Stamps), stats.Zero, stats.Descriptors,
		time.Since(start).Round(time.Second))

	var gz bytes.Buffer
	if err := im.Write(&gz); err != nil {
		return err
	}
	back, err := skel.Read(bytes.NewReader(gz.Bytes()))
	if err != nil || back.Size != im.Size || len(back.Stored) != len(im.Stored) {
		return fmt.Errorf("self-check: skeleton does not read back: %w", err)
	}
	if gz.Len() >= maxFixture {
		return fmt.Errorf("self-check: skeleton is %d bytes, limit %d", gz.Len(), maxFixture)
	}

	l, err := skelgen.Oracle(ctx, im, sevenZip, tmp)
	if err != nil {
		return err
	}
	l.Fixture = j.f.name
	if err := j.check(ctx, l, sevenZip); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Join(out, "fixtures"), 0o755); err != nil { //nolint:gosec // G301: committed test data is world readable
		return err
	}
	if err := os.MkdirAll(filepath.Join(out, "expected"), 0o755); err != nil { //nolint:gosec // G301: committed test data is world readable
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "fixtures", j.f.name+".skel.gz"), gz.Bytes(), 0o644); err != nil { //nolint:gosec // G306: committed test data is world readable
		return err
	}
	var lb bytes.Buffer
	if err := l.Write(&lb); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "expected", j.f.name+".txt"), lb.Bytes(), 0o644); err != nil { //nolint:gosec // G306: committed test data is world readable
		return err
	}
	fmt.Printf("%s: wrote %d byte skeleton and %d entries (normalized %v, 7z status %s)\n", j.f.name, gz.Len(), len(l.Entries), l.Normalized, l.SevenZipStatus)
	return nil
}

// check runs the self-checks of design 11.1: the skeleton listing equals
// 7-Zip's listing of the real image when 7-Zip opens it, the counts equal
// the survey, and normalisation happened exactly for the images that need
// it.
func (j job) check(ctx context.Context, l skelgen.Listing, sevenZip string) error {
	files, dirs := 0, 1 // the root is not listed
	for _, e := range l.Entries {
		if e.Dir {
			dirs++
		} else {
			files++
		}
	}
	fmt.Printf("%s: skeleton listing %d files, %d dirs with the root\n", j.f.name, files, dirs)
	if j.f.files != 0 && (files != j.f.files || dirs != j.f.dirs) {
		return fmt.Errorf("self-check: %d files / %d dirs, survey %d / %d", files, dirs, j.f.files, j.f.dirs)
	}
	if j.f.files != 0 && l.Normalized != j.f.normalized {
		return fmt.Errorf("self-check: normalized %v, want %v", l.Normalized, j.f.normalized)
	}
	onDisc, err := skelgen.SevenZipList(ctx, sevenZip, j.path)
	if err != nil {
		var se *skelgen.SevenZipError
		if l.Normalized && errors.As(err, &se) {
			fmt.Printf("%s: 7-Zip refuses the real image as expected; listing check skipped\n", j.f.name)
			return nil
		}
		return err
	}
	if l.Normalized {
		return errors.New("self-check: 7-Zip opens the real image, yet the skeleton needed normalisation")
	}
	key := func(e skelgen.Entry) skelgen.Entry { return skelgen.Entry{Path: e.Path, Dir: e.Dir, Size: e.Size} }
	if len(onDisc) != len(l.Entries) {
		return fmt.Errorf("self-check: real image lists %d entries, skeleton %d", len(onDisc), len(l.Entries))
	}
	for i := range onDisc {
		if key(onDisc[i]) != key(l.Entries[i]) {
			return fmt.Errorf("self-check: entry %d: real %+v, skeleton %+v", i, onDisc[i], l.Entries[i])
		}
	}
	fmt.Printf("%s: skeleton listing equals 7-Zip's listing of the real image (%d entries)\n", j.f.name, len(onDisc))
	return nil
}
