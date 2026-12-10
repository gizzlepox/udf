package udftest

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestBuild_AcceptedBy7z feeds built images to 7-Zip, a reader written
// independently of this module, and compares its listing and extracted bytes
// with the Spec. It guards the builder against misreading the standard the
// same way as the decoders. 7-Zip must exit 0 without any error or warning.
//
// Covered here: FE and EFE (files and directories), short_ad and long_ad,
// multi-extent files including one above 2^30 bytes, embedded files and
// directories, 8-bit, 16-bit and surrogate pair names, hidden and deleted
// FIDs, FIDs padded to block boundaries (FIDsPerBlockLimit), bridge VRS,
// metadata partition with duplicate mirror. Not covered by any external
// oracle, because 7-Zip rejects them: AED chains, sparse extents (types 1
// and 2), ext_ad and strategy 4096. Those rest on the hand decoding tests in
// builder_test.go only.
func TestBuild_AcceptedBy7z(t *testing.T) {
	sevenZip, err := exec.LookPath("7z")
	if err != nil {
		t.Skip("7z not on PATH")
	}
	var many []Node
	for i := range 12 {
		many = append(many, File{Name: fmt.Sprintf("p%02d", i), Data: []byte{byte(i)}})
	}
	tree := func(fileForm int, efe bool) Dir {
		return Dir{Children: []Node{
			Dir{Name: "VIDEO_TS", Extended: efe, Children: []Node{
				File{Name: "VIDEO_TS.IFO", Data: []byte("DVDVIDEO-VMG"), Form: fileForm, Extended: efe},
				File{
					Name: "VTS_01_1.VOB", Size: 9*2048 + 77, ExtentBytes: 2 * 2048, Form: fileForm,
					Pattern: func(off int64) byte { return byte(off*31 + off>>11) },
				},
				Dir{Name: "SUB", Children: []Node{
					Dir{Name: "DEEP", Children: []Node{File{Name: "leaf.bin", Data: []byte{1, 2, 3}, Form: FormLong}}},
				}},
			}},
			Dir{Name: "AUDIO_TS"},
			Dir{Name: "EMBEDDED", Embedded: true, Children: []Node{
				File{Name: "inline.txt", Data: []byte("embedded data"), Form: FormEmbedded},
				File{Name: "inline-efe.txt", Data: []byte("embedded in an EFE"), Form: FormEmbedded, Extended: efe},
			}},
			Dir{Name: "PADDED", FIDsPerBlockLimit: 5, Children: many},
			File{Name: "Gänsehirtin.txt", Data: []byte("8-bit name"), Form: fileForm},
			File{Name: "日本語.txt", NameID: 16, Data: []byte("16-bit name"), Form: fileForm},
			File{Name: "smile \U0001F600.txt", Data: []byte("surrogate pair"), Form: fileForm},
			File{Name: "long-ad.bin", Data: bytes.Repeat([]byte("L"), 5000), Form: FormLong},
			File{Name: "hidden.txt", Hidden: true, Data: []byte("hidden"), Form: fileForm},
			File{Name: "deleted.txt", Deleted: true},
			File{Name: "empty", Form: fileForm},
			File{Name: "over-1GiB.bin", Size: 1<<30 + 5*2048 + 3, Fill: stampFill, Form: fileForm, Extended: efe},
		}}
	}
	for name, spec := range map[string]Spec{
		"udf102":   {Revision: 0x0102, Bridge: true, Root: tree(FormShort, false)},
		"udf250md": {Revision: 0x0250, Metadata: true, DuplicateMetadata: true, Root: tree(FormLong, true)},
	} {
		t.Run(name, func(t *testing.T) {
			im, _ := mustBuild(t, spec)
			path := filepath.Join(t.TempDir(), name+".iso")
			if err := im.WriteFile(path); err != nil {
				t.Fatal(err)
			}
			want := expectedListing(t, spec.Root)

			out, err := exec.Command(sevenZip, "l", "-slt", "-tudf", path).CombinedOutput()
			if err != nil {
				t.Fatalf("7z l: %v\n%s", err, out)
			}
			if bytes.Contains(out, []byte("ERRORS:")) || bytes.Contains(out, []byte("WARNINGS:")) {
				t.Fatalf("7z l reports errors or warnings:\n%s", out)
			}
			got := parse7zListing(t, out)
			if !equalListings(got, want) {
				t.Fatalf("7z listing\n%v\nwant\n%v", got, want)
			}

			// 7z x -so concatenates the files in listing order; hash it
			// as a stream so the large file is never held in memory.
			cmd := exec.Command(sevenZip, "x", "-so", "-tudf", path)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			r := bufio.NewReaderSize(stdout, 1<<20)
			for _, e := range got {
				if e.dir {
					continue
				}
				h := sha256.New()
				if n, err := io.CopyN(h, r, e.size); err != nil {
					t.Fatalf("%s: stream ended after %d of %d bytes: %v", e.path, n, e.size, err)
				}
				if s := hex.EncodeToString(h.Sum(nil)); s != want[e.path].sha {
					t.Errorf("%s: sha256 %s, want %s", e.path, s, want[e.path].sha)
				}
			}
			if n, _ := io.Copy(io.Discard, r); n != 0 {
				t.Errorf("stream has %d bytes after the last file", n)
			}
			if err := cmd.Wait(); err != nil || stderr.Len() > 0 {
				t.Fatalf("7z x: %v\n%s", err, stderr.Bytes())
			}
		})
	}
}

// stampFill writes 1 plus the file offset of every 2048-byte unit, big
// endian, into the unit's first 8 bytes and zeros elsewhere: cheap for large
// files, while every sector still proves its place in the file.
func stampFill(off int64, p []byte) {
	clear(p)
	end := off + int64(len(p))
	for u := off / 2048 * 2048; u < end; u += 2048 {
		var st [8]byte
		binary.BigEndian.PutUint64(st[:], uint64(u)+1)
		from, to := max(u, off), min(u+8, end)
		if from < to {
			copy(p[from-off:to-off], st[from-u:to-u])
		}
	}
}

type listEntry struct {
	path string
	dir  bool
	size int64
	sha  string
}

func expectedListing(t *testing.T, root Dir) map[string]listEntry {
	t.Helper()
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
				if n.Deleted {
					continue
				}
				p := prefix + n.Name
				h := sha256.New()
				size, err := n.WriteContent(h)
				if err != nil {
					t.Fatal(err)
				}
				m[p] = listEntry{path: p, size: size, sha: hex.EncodeToString(h.Sum(nil))}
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
