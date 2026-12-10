package udftest

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestBuild_AcceptedBy7z feeds built images to 7-Zip, a reader written
// independently of this module, and compares its listing and extracted bytes
// with the Spec. It guards the builder against misreading the standard the
// same way as the decoders.
func TestBuild_AcceptedBy7z(t *testing.T) {
	sevenZip, err := exec.LookPath("7z")
	if err != nil {
		t.Skip("7z not on PATH")
	}
	tree := func(fileForm int) Dir {
		return Dir{Children: []Node{
			Dir{Name: "VIDEO_TS", Children: []Node{
				File{Name: "VIDEO_TS.IFO", Data: []byte("DVDVIDEO-VMG"), Form: fileForm},
				File{
					Name: "VTS_01_1.VOB", Size: 9*2048 + 77, ExtentBytes: 2 * 2048, Form: fileForm,
					Pattern: func(off int64) byte { return byte(off*31 + off>>11) },
				},
				Dir{Name: "SUB", Children: []Node{
					Dir{Name: "DEEP", Children: []Node{File{Name: "leaf.bin", Data: []byte{1, 2, 3}, Form: FormLong}}},
				}},
			}},
			Dir{Name: "AUDIO_TS"},
			File{Name: "Gänsehirtin.txt", Data: []byte("8-bit name"), Form: fileForm},
			File{Name: "日本語.txt", NameID: 16, Data: []byte("16-bit name"), Form: fileForm},
			File{Name: "smile \U0001F600.txt", Data: []byte("surrogate pair"), Form: fileForm},
			File{Name: "long-ad.bin", Data: bytes.Repeat([]byte("L"), 5000), Form: FormLong},
			File{Name: "empty", Form: fileForm},
		}}
	}
	for name, spec := range map[string]Spec{
		"udf102":   {Revision: 0x0102, Bridge: true, Root: tree(FormShort)},
		"udf250md": {Revision: 0x0250, Metadata: true, DuplicateMetadata: true, Root: tree(FormLong)},
	} {
		t.Run(name, func(t *testing.T) {
			im, _ := mustBuild(t, spec)
			path := filepath.Join(t.TempDir(), name+".iso")
			if err := im.WriteFile(path); err != nil {
				t.Fatal(err)
			}
			want := expectedListing(spec.Root)

			out, errOut, err := run7z(sevenZip, "l", "-slt", "-tudf", path)
			check7zErrors(t, "7z l", spec.Metadata, out, errOut, err)
			got := parse7zListing(t, out)
			if !equalListings(got, want) {
				t.Fatalf("7z listing\n%v\nwant\n%v", got, want)
			}

			stream, errOut, err := run7z(sevenZip, "x", "-so", "-tudf", path)
			check7zErrors(t, "7z x", spec.Metadata, nil, errOut, err)
			// 7z x -so concatenates the files in listing order.
			off := int64(0)
			for _, e := range got {
				if e.dir {
					continue
				}
				if off+e.size > int64(len(stream)) {
					t.Fatalf("stream too short for %s", e.path)
				}
				sum := sha256.Sum256(stream[off : off+e.size])
				if h := hex.EncodeToString(sum[:]); h != want[e.path].sha {
					t.Errorf("%s: sha256 %s, want %s", e.path, h, want[e.path].sha)
				}
				off += e.size
			}
			if off != int64(len(stream)) {
				t.Errorf("stream has %d bytes, files %d", len(stream), off)
			}
		})
	}
}

func run7z(bin string, args ...string) (stdout, stderr []byte, err error) {
	cmd := exec.Command(bin, args...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return o.Bytes(), e.Bytes(), err
}

// check7zErrors fails unless 7-Zip succeeded, with one exception for images
// with a metadata partition: 7-Zip scans for the end anchor only from the
// end of the last extent it read and skips zero sectors on the way
// (CInArchive::Open2, NoEndAnchor, reported as "Headers Error" with the
// warning "There are data after the end of archive"). It does not read the
// Mirror File, which lies after the file data, so it stops there. That is a
// heuristic of 7-Zip about the archive tail, not a rule of UDF, and the
// listing and data are still checked in full.
func check7zErrors(t *testing.T, what string, metadata bool, stdout, stderr []byte, err error) {
	t.Helper()
	if err == nil {
		return
	}
	var ee *exec.ExitError
	if !metadata || !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("%s: %v\n%s%s", what, err, stdout, stderr)
	}
	all := string(stdout) + string(stderr)
	for _, line := range strings.Split(all, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "ERRORS:", line == "WARNINGS:", line == "Headers Error",
			line == "There are data after the end of archive",
			strings.HasPrefix(line, "Errors: 1"), strings.HasPrefix(line, "Warnings: 1"):
		case strings.Contains(strings.ToLower(line), "error"),
			strings.Contains(strings.ToLower(line), "unsupported"),
			strings.Contains(strings.ToLower(line), "warning"):
			t.Fatalf("%s: unexpected 7-Zip message %q\n%s", what, line, all)
		}
	}
	if !strings.Contains(all, "Headers Error") {
		t.Fatalf("%s: exit status 2 without Headers Error\n%s", what, all)
	}
}

type listEntry struct {
	path string
	dir  bool
	size int64
	sha  string
}

func expectedListing(root Dir) map[string]listEntry {
	m := map[string]listEntry{}
	var walk func(prefix string, d Dir)
	walk = func(prefix string, d Dir) {
		for _, n := range d.Children {
			switch n := n.(type) {
			case Dir:
				p := prefix + n.Name
				m[p] = listEntry{path: p, dir: true}
				walk(p+"/", n)
			case File:
				p := prefix + n.Name
				c := n.Content()
				sum := sha256.Sum256(c)
				m[p] = listEntry{path: p, size: int64(len(c)), sha: hex.EncodeToString(sum[:])}
			}
		}
	}
	walk("", root)
	return m
}

// parse7zListing reads the blocks of `7z l -slt` after the "----------"
// separator: Path, Folder and Size lines.
func parse7zListing(t *testing.T, out []byte) []listEntry {
	t.Helper()
	var list []listEntry
	sc := bufio.NewScanner(bytes.NewReader(out))
	started := false
	var cur *listEntry
	for sc.Scan() {
		line := sc.Text()
		if line == "----------" {
			started = true
			continue
		}
		if !started {
			continue
		}
		k, v, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		switch k {
		case "Path":
			list = append(list, listEntry{path: v})
			cur = &list[len(list)-1]
		case "Folder":
			cur.dir = v == "+"
		case "Size":
			if v != "" {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					t.Fatalf("size %q: %v", v, err)
				}
				cur.size = n
			}
		}
	}
	return list
}

func equalListings(got []listEntry, want map[string]listEntry) bool {
	if len(got) != len(want) {
		return false
	}
	for _, g := range got {
		w, ok := want[g.path]
		if !ok || w.dir != g.dir || !g.dir && w.size != g.size {
			return false
		}
	}
	return true
}

func (e listEntry) String() string {
	if e.dir {
		return "D " + e.path
	}
	return "F " + e.path + " " + strconv.FormatInt(e.size, 10)
}
