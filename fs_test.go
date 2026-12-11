package udf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf16"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/skelgen"
	"github.com/gizzlepox/udf/internal/udftest"
)

// mustOpen is Open that fails the test on an error.
func mustOpen(t testing.TB, r io.ReaderAt, size int64) *FS {
	t.Helper()
	f, err := Open(r, size)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return f
}

// openFixtureFS opens a skeleton fixture with Open.
func openFixtureFS(t testing.TB, name string) (*FS, *skel.Image) {
	t.Helper()
	im := openFixture(t, name)
	return mustOpen(t, im, im.Size), im
}

// buildFS builds a builder image and opens it with Open.
func buildFS(t *testing.T, s udftest.Spec) (*FS, *udftest.Image, *udftest.Layout) {
	t.Helper()
	im, lay := buildImage(t, s)
	return mustOpen(t, im, im.Size()), im, lay
}

// rootOf builds an image whose root holds children and opens it.
func rootOf(t *testing.T, children ...udftest.Node) (*FS, *udftest.Image, *udftest.Layout) {
	t.Helper()
	return buildFS(t, udftest.Spec{Root: udftest.Dir{Children: children}})
}

// wantPathError fails the test unless err is an *fs.PathError of op and
// name whose cause matches target.
func wantPathError(t *testing.T, err error, op, name string, target error) {
	t.Helper()
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("%s %q: error %v (%T), want an *fs.PathError", op, name, err, err)
	}
	if pe.Op != op || pe.Path != name {
		t.Errorf("PathError Op %q Path %q, want %q %q", pe.Op, pe.Path, op, name)
	}
	if !errors.Is(err, target) {
		t.Errorf("%s %q: error %v does not match %v", op, name, err, target)
	}
}

// fsRead returns the content of name, read with fs.ReadFile.
func fsRead(t *testing.T, fsys fs.FS, name string) string {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", name, err)
	}
	return string(b)
}

// pc is a Path Component (ECMA-167 4/14.16.1) for the builder.
func pc(typ uint8, name string) udftest.PathComponent {
	return udftest.PathComponent{Type: typ, Name: name}
}

// link is a symbolic link of the builder.
func link(name string, comps ...udftest.PathComponent) udftest.Symlink {
	return udftest.Symlink{Name: name, Components: comps}
}

// Names of the synthetic tree: a name with a surrogate pair recorded with
// Compression ID 16 (UDF 2.50 2.1.1), and the name a UNIX reader shows
// for the recorded name "a/b.txt" (UDF 2.50 4.2.2.1.5 steps 3 and 5).
var (
	wideName       = "Gänsehirtin 日本語 \U0001D11E.txt"
	translatedName = "a_b#" + nameCRC(utf16.Encode([]rune("a/b.txt"))) + ".txt"
)

// syntheticTree is a tree with every kind of file the builder records:
// nested, empty and embedded directories, an empty, an embedded, a sparse
// and an AED file, a 16-bit name, a name needing translation, a hidden
// file and symbolic links to a file, to a directory and through the
// parent directory.
func syntheticTree() udftest.Dir {
	return udftest.Dir{Children: []udftest.Node{
		udftest.Dir{Name: "a", Children: []udftest.Node{
			udftest.Dir{Name: "b", Children: []udftest.Node{
				udftest.File{Name: "deep.txt", Data: []byte("deep")},
			}},
			udftest.File{Name: "x.bin", Size: 5000, Pattern: pattern},
		}},
		udftest.Dir{Name: "empty"},
		udftest.Dir{Name: "emb", Embedded: true, Children: []udftest.Node{
			udftest.File{Name: "in.txt", Data: []byte("inside")},
		}},
		udftest.Dir{Name: "c", Children: []udftest.Node{
			link("up", pc(3, ""), pc(5, "embedded.txt")),
		}},
		udftest.File{Name: "empty.txt"},
		udftest.File{Name: "embedded.txt", Form: udftest.FormEmbedded, Data: []byte("hello")},
		udftest.File{
			Name: "sparse.bin", Size: 3*sectorSize + 100, Pattern: pattern,
			Sparse: []udftest.Range{{Off: sectorSize, Len: sectorSize}},
		},
		udftest.File{Name: "aed.bin", Size: 10 * sectorSize, Pattern: pattern, ExtentBytes: sectorSize, AEDEvery: 2},
		udftest.File{Name: wideName, NameID: 16, Data: []byte("wide")},
		udftest.File{Name: "a/b.txt", Data: []byte("slash")},
		udftest.File{Name: "hidden.txt", Hidden: true, Data: []byte("hidden")},
		link("link-file", pc(5, "embedded.txt")),
		link("link-dir", pc(5, "a"), pc(5, "b")),
		link("abs", pc(2, ""), pc(5, "a")),
	}}
}

// syntheticPaths lists every path of syntheticTree.
var syntheticPaths = []string{
	"a", "a/b", "a/b/deep.txt", "a/x.bin", "empty", "emb", "emb/in.txt", "c", "c/up",
	"empty.txt", "embedded.txt", "sparse.bin", "aed.bin", wideName, translatedName,
	"hidden.txt", "link-file", "link-dir", "abs",
}

func TestFSTest_Synthetic(t *testing.T) {
	for _, s := range []udftest.Spec{
		{Revision: 0x0102, Root: syntheticTree()},
		{Revision: 0x0250, Root: syntheticTree()},
		{Revision: 0x0250, Metadata: true, DuplicateMetadata: true, Root: syntheticTree()},
	} {
		t.Run(hex4(s.Revision)+map[bool]string{true: "-metadata"}[s.Metadata], func(t *testing.T) {
			fsys, _, _ := buildFS(t, s)
			if err := fstest.TestFS(fsys, syntheticPaths...); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{
				"a/b/deep.txt": "deep", "emb/in.txt": "inside", "embedded.txt": "hello",
				wideName: "wide", translatedName: "slash", "hidden.txt": "hidden", "empty.txt": "",
				"c/up": "hello", "link-file": "hello", "link-dir/deep.txt": "deep", "abs/b/deep.txt": "deep",
			} {
				if got := fsRead(t, fsys, name); got != want {
					t.Errorf("%s holds %q, want %q", name, got, want)
				}
			}
			for name, size := range map[string]int64{"a/x.bin": 5000, "sparse.bin": 3*sectorSize + 100, "aed.bin": 10 * sectorSize} {
				b := []byte(fsRead(t, fsys, name))
				if int64(len(b)) != size {
					t.Fatalf("%s: %d bytes, want %d", name, len(b), size)
				}
				for i, c := range b {
					want := pattern(int64(i))
					if name == "sparse.bin" && i >= sectorSize && i < 2*sectorSize {
						want = 0
					}
					if c != want {
						t.Fatalf("%s: byte %d is %#x, want %#x", name, i, c, want)
					}
				}
			}
		})
	}
}

// listingPaths returns the paths of l below dir, relative to it.
func listingPaths(l skelgen.Listing, dir string) []string {
	var out []string
	for _, e := range l.Entries {
		if rel, ok := strings.CutPrefix(e.Path, dir+"/"); ok {
			out = append(out, rel)
		}
	}
	return out
}

func TestFSTest_FixtureSubtrees(t *testing.T) {
	subtrees := map[string][]string{
		"dvd102_apple":  {"AUDIO_TS"},
		"dvd102_vso":    {"AUDIO_TS"},
		"bd250_imgburn": {"BDMV/PLAYLIST", "BDMV/CLIPINF", "CERTIFICATE"},
		"bd250_winiso":  {"BDMV/PLAYLIST", "BDMV/CLIPINF", "CERTIFICATE"},
	}
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			fsys, _ := openFixtureFS(t, name)
			l := expectedListing(t, name)
			for _, dir := range subtrees[name] {
				sub, err := fs.Sub(fsys, dir)
				if err != nil {
					t.Fatal(err)
				}
				want := listingPaths(l, dir)
				if err := fstest.TestFS(sub, want...); err != nil {
					t.Errorf("%s: %v", dir, err)
				}
			}
		})
	}
}

// hashFile returns the SHA-256 of the whole file name, or of its sampled
// windows (skel.Windows) when windows is true, read with ReadAt.
func hashFile(t testing.TB, fsys *FS, name string, windows bool) string {
	t.Helper()
	f, err := fsys.OpenFile(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	ranges := []skel.Range{{Off: 0, Len: fi.Size()}}
	if windows {
		ranges = skel.Windows(fi.Size())
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for _, r := range ranges {
		for off := r.Off; off < r.Off+r.Len; {
			p := buf[:min(int64(len(buf)), r.Off+r.Len-off)]
			n, err := f.ReadAt(p, off)
			if n != len(p) || err != nil && (!errors.Is(err, io.EOF) || off+int64(n) != fi.Size()) {
				t.Fatalf("%s: ReadAt(%d) = %d, %v", name, off, n, err)
			}
			h.Write(p)
			off += int64(n)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// fullHashLimit is the size up to which the oracle test hashes whole
// files; larger files are hashed over their windows unless UDF_FULL_HASH=1
// (design 11.1).
const fullHashLimit = 256 << 20

func TestFS_ListingMatchesOracle(t *testing.T) {
	full := os.Getenv("UDF_FULL_HASH") == "1"
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fsys, _ := openFixtureFS(t, name)
			var got []skelgen.Entry
			err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if p == "." {
					return nil
				}
				e := skelgen.Entry{Path: p, Dir: d.IsDir()}
				if !d.IsDir() {
					fi, err := d.Info()
					if err != nil {
						return err
					}
					e.Size = fi.Size()
				}
				got = append(got, e)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			want := expectedListing(t, name).Entries
			slices.SortFunc(got, func(a, b skelgen.Entry) int { return strings.Compare(a.Path, b.Path) })
			if len(got) != len(want) {
				t.Fatalf("%d entries, want %d", len(got), len(want))
			}
			for i, w := range want {
				g := got[i]
				if g.Path != w.Path || g.Dir != w.Dir || g.Size != w.Size {
					t.Fatalf("entry %d: %s dir %v size %d, want %s dir %v size %d",
						i, g.Path, g.Dir, g.Size, w.Path, w.Dir, w.Size)
				}
				if w.Dir {
					continue
				}
				if full || w.Size <= fullHashLimit {
					if h := hashFile(t, fsys, w.Path, false); h != w.SHA256 {
						t.Errorf("%s: SHA-256 %s, want %s", w.Path, h, w.SHA256)
					}
					continue
				}
				if h := hashFile(t, fsys, w.Path, true); h != w.WindowsSHA256 {
					t.Errorf("%s: window SHA-256 %s, want %s", w.Path, h, w.WindowsSHA256)
				}
			}
		})
	}
}

func TestFS_SurveyCounts(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			fsys, _ := openFixtureFS(t, name)
			sv := survey[name]
			var files, dirs uint32
			var largest int64
			over := 0
			err := fs.WalkDir(fsys, ".", func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					dirs++
					return nil
				}
				files++
				fi, err := d.Info()
				if err != nil {
					return err
				}
				largest = max(largest, fi.Size())
				if fi.Size() > 1<<30 {
					over++
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if files != sv.files || dirs != sv.dirs || largest != sv.largest || over != sv.over1GiB {
				t.Errorf("files %d dirs %d largest %d over 1 GiB %d; survey %d %d %d %d",
					files, dirs, largest, over, sv.files, sv.dirs, sv.largest, sv.over1GiB)
			}
		})
	}
}

// Volume facts read off the fixture bytes with a throwaway script that
// does not use this package: the Primary Volume Descriptor (ECMA-167
// 3/10.1) and Logical Volume Descriptor (3/10.6) of the sequence the
// anchor names, and the Minimum UDF Read Revision of the LVID (UDF 2.50
// 2.2.6.4) as design 3.1 records it. The winiso disc holds an older
// sequence at sector 32 ("König Drosselbart", "*Ulead Systems USA Inc."),
// which its anchor does not name.
var volumeFacts = map[string]VolumeInfo{
	"dvd102_apple": {
		VolumeID: "DIE_ZERTANZTEN_SCHUHE", VolumeSetID: "9011141EAPPLEDSPDIE_ZERTANZTEN_SCHUHE",
		LogicalVolumeID: "DIE_ZERTANZTEN_SCHUHE", Revision: 0x0102, MinReadRevision: 0x0102,
		RecordingTime:    time.Date(2010, 8, 2, 17, 0, 36, 0, time.UTC), // time zone -2047: UTC
		ImplementationID: "*Apple Computer, Inc.", BlockSize: 2048,
	},
	"dvd102_vso": {
		VolumeID: "DIE_GAENSEHIRTIN_AM_BRUNNEN", VolumeSetID: "417D06E5________DIE_GAENSEHIRTIN_AM_BRUNNEN",
		LogicalVolumeID: "DIE_GAENSEHIRTIN_AM_BRUNNEN", Revision: 0x0102, MinReadRevision: 0x0102,
		RecordingTime:    time.Date(2012, 11, 29, 0, 55, 11, 0, time.UTC), // 01:55:11 at +60
		ImplementationID: "*VsoSoftware", BlockSize: 2048,
	},
	"bd250_imgburn": {
		VolumeID: "6423327_Rotkaeppchen_DEFA_BD", VolumeSetID: "5705074E00A91048",
		LogicalVolumeID: "6423327_Rotkaeppchen_DEFA_BD", Revision: 0x0250, MinReadRevision: 0x0250,
		RecordingTime:    time.Date(2023, 8, 4, 22, 58, 29, 187_000_000, time.UTC), // 00:58:29.187 on 5 August at +120
		ImplementationID: "*ImgBurn", BlockSize: 2048,
	},
	"bd250_winiso": {
		VolumeID: "Koenig Drosselbart", VolumeSetID: "4E92841E4E928407",
		LogicalVolumeID: "Koenig Drosselbart", Revision: 0x0250, MinReadRevision: 0x0250,
		RecordingTime:    time.Date(2014, 8, 9, 22, 0, 11, 0, time.UTC), // time zone 0
		ImplementationID: "*ZJMedia winiso", BlockSize: 2048,
	},
}

func TestFS_VolumeInfo(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			fsys, _ := openFixtureFS(t, name)
			got, want := fsys.VolumeInfo(), volumeFacts[name]
			if !got.RecordingTime.Equal(want.RecordingTime) || got.RecordingTime.Location() != time.UTC {
				t.Errorf("RecordingTime %v, want %v", got.RecordingTime, want.RecordingTime)
			}
			got.RecordingTime, want.RecordingTime = time.Time{}, time.Time{}
			if got != want {
				t.Errorf("VolumeInfo\n%+v, want\n%+v", got, want)
			}
			if got.VolumeID != survey[name].volumeID || got.Revision != survey[name].revision {
				t.Errorf("VolumeID %q revision %#x; survey %q %#x", got.VolumeID, got.Revision,
					survey[name].volumeID, survey[name].revision)
			}
			if fsys.VolumeID() != want.VolumeID || fsys.Revision() != want.Revision {
				t.Errorf("VolumeID() %q Revision() %#x", fsys.VolumeID(), fsys.Revision())
			}
		})
	}
}

func TestFS_VolumeInfoSynthetic(t *testing.T) {
	fsys, _, _ := rootOf(t)
	got := fsys.VolumeInfo()
	if got.VolumeID != udftest.VolumeID || got.VolumeSetID != udftest.VolumeSetID ||
		got.LogicalVolumeID != udftest.LogicalVolumeID || got.ImplementationID != udftest.ImplementationID ||
		got.Revision != 0x0250 || got.MinReadRevision != 0x0250 || got.BlockSize != 2048 ||
		!got.RecordingTime.Equal(udftest.DefaultTime) {
		t.Errorf("VolumeInfo %+v", got)
	}
}

func TestFS_Modes(t *testing.T) {
	for _, c := range []struct {
		fixture   string
		file, dir fs.FileMode
	}{
		{"dvd102_apple", 0o444, fs.ModeDir | 0o555},
		{"dvd102_vso", 0o444, fs.ModeDir | 0o555},
		{"bd250_imgburn", 0o555, fs.ModeDir | 0o555},
		{"bd250_winiso", 0o444, fs.ModeDir | 0o555},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			fsys, _ := openFixtureFS(t, c.fixture)
			err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				fi, err := d.Info()
				if err != nil {
					return err
				}
				want := c.file
				if d.IsDir() {
					want = c.dir
				}
				if fi.Mode() != want || d.Type() != want.Type() {
					t.Errorf("%s: mode %v type %v, want %v", p, fi.Mode(), d.Type(), want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("synthetic", func(t *testing.T) {
		// Permissions bits 0 to 14 (ECMA-167 4/14.9.5, UDF 2.50 3.3.3.3);
		// ChAttr and Delete bits are dropped.
		_, im, lay := rootOf(
			t,
			udftest.File{Name: "rwx", Permissions: 0x7FFF},
			udftest.File{Name: "owner", Permissions: 0x1C00},
			udftest.File{Name: "group", Permissions: 0x00E0},
			udftest.File{Name: "other", Permissions: 0x0007},
			udftest.File{Name: "mixed", Permissions: 0x1000 | 0x0040 | 0x0001 | 0x2000 | 0x0210},
			udftest.File{Name: "flags", Permissions: 0x1084},
		)
		// ICB Tag Flags bits 6 to 8: setuid, setgid, sticky (ECMA-167
		// 4/14.6.8, UDF 2.50 3.3.2.1.3); bit 5 (archive) is dropped.
		flags := lay.Entries["flags"].Sector
		patchRetag(im, flags, feFlags, []byte{0x20 | 0x40 | 0x80, 0x01})
		fsys := mustOpen(t, im, im.Size())
		for name, want := range map[string]fs.FileMode{
			"rwx": 0o777, "owner": 0o700, "group": 0o070, "other": 0o007, "mixed": 0o421,
			"flags": 0o444 | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky,
		} {
			fi, err := fsys.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode() != want {
				t.Errorf("%s: mode %v, want %v", name, fi.Mode(), want)
			}
		}
		if fi, err := fsys.Stat("."); err != nil || fi.Mode() != fs.ModeDir|0o555 || fi.Name() != "." {
			t.Errorf("Stat(.) = %v %v, %v", fi.Name(), fi.Mode(), err)
		}
	})
}

func TestFS_ModTimeUTC(t *testing.T) {
	// Modification Date and Time (ECMA-167 4/14.9.13) recorded in the File
	// Entries, read off the fixture bytes with a throwaway script, with
	// their recorded time zones (ECMA-167 1/7.3.1, UDF 2.50 2.1.4.1).
	for _, c := range []struct {
		fixture, path string
		want          time.Time
	}{
		// Apple root: 2010-08-02 17:00:36, time zone -2047 (unspecified):
		// read as UTC (UDF 2.50 2.1.4.1 NOTE).
		{"dvd102_apple", ".", time.Date(2010, 8, 2, 17, 0, 36, 0, time.UTC)},
		// Apple files: 11:10:01 at +120 minutes.
		{"dvd102_apple", "VIDEO_TS/VTS_01_1.VOB", time.Date(2010, 8, 2, 9, 10, 1, 0, time.UTC)},
		{"dvd102_apple", "AUDIO_TS", time.Date(2010, 8, 2, 9, 29, 14, 0, time.UTC)},
		// VSO: 01:55:11 and 01:55:05 at +60 minutes, one hour earlier in UTC.
		{"dvd102_vso", ".", time.Date(2012, 11, 29, 0, 55, 11, 0, time.UTC)},
		{"dvd102_vso", "VIDEO_TS", time.Date(2012, 11, 29, 0, 55, 5, 0, time.UTC)},
		{"dvd102_vso", "AUDIO_TS", time.Date(2012, 11, 29, 0, 50, 46, 0, time.UTC)},
	} {
		t.Run(c.fixture+"/"+c.path, func(t *testing.T) {
			fsys, _ := openFixtureFS(t, c.fixture)
			fi, err := fsys.Stat(c.path)
			if err != nil {
				t.Fatal(err)
			}
			got := fi.ModTime()
			if !got.Equal(c.want) || got.Location() != time.UTC {
				t.Errorf("ModTime %v, want %v", got, c.want)
			}
		})
	}
	t.Run("synthetic", func(t *testing.T) {
		when := time.Date(2020, 2, 29, 23, 30, 0, 0, time.UTC)
		fsys, _, _ := rootOf(
			t,
			udftest.File{Name: "east", ModTime: when, TZ: 90},
			udftest.File{Name: "west", ModTime: when, TZ: -300},
			udftest.File{Name: "unspecified", ModTime: when, TZ: -2047},
		)
		// The builder records the wall time at each offset, so every entry
		// holds the same instant: 01:00 on 1 March at +90, 18:30 at -300.
		for name, want := range map[string]time.Time{"east": when, "west": when, "unspecified": when} {
			fi, err := fsys.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.ModTime(); !got.Equal(want) || got.Location() != time.UTC {
				t.Errorf("%s: ModTime %v, want %v", name, got, want)
			}
		}
	})
}

func TestFS_EntryInfo(t *testing.T) {
	fsys, _, _ := buildFS(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "fe", UID: 1000, GID: 100, Data: []byte("x")},
		udftest.File{Name: "efe", Extended: true, UID: 0xFFFFFFFF, GID: 0xFFFFFFFF, Hidden: true},
	}}})
	fi, err := fsys.Stat("fe")
	if err != nil {
		t.Fatal(err)
	}
	ei, ok := fi.Sys().(*EntryInfo)
	if !ok {
		t.Fatalf("Sys() is %T, want *EntryInfo", fi.Sys())
	}
	if ei.FileType != 5 || ei.UID != 1000 || ei.GID != 100 || ei.LinkCount != 1 || ei.Hidden || ei.Extended ||
		!ei.CreationTime.IsZero() || !ei.AccessTime.Equal(udftest.DefaultTime) || !ei.AttrTime.Equal(udftest.DefaultTime) {
		t.Errorf("fe: %+v", ei)
	}
	fi, err = fsys.Lstat("efe")
	if err != nil {
		t.Fatal(err)
	}
	ei = fi.Sys().(*EntryInfo)
	if !ei.Extended || !ei.Hidden || ei.UID != 0xFFFFFFFF || !ei.CreationTime.Equal(udftest.DefaultTime) {
		t.Errorf("efe: %+v", ei)
	}
	if ei.UniqueID == 0 {
		t.Errorf("efe: unique ID %d", ei.UniqueID)
	}
}

// readLinkTarget is ReadLink that fails the test on an error.
func readLinkTarget(t *testing.T, fsys *FS, name string) string {
	t.Helper()
	s, err := fsys.ReadLink(name)
	if err != nil {
		t.Fatalf("ReadLink(%q): %v", name, err)
	}
	return s
}

func TestFS_Symlinks(t *testing.T) {
	// A chain of 41 links: chain0 needs 41 hops, chain1 40 (design 9).
	children := []udftest.Node{
		udftest.Dir{Name: "d", Children: []udftest.Node{
			udftest.File{Name: "f", Data: []byte("file")},
			link("up", pc(3, ""), pc(5, "top")),
			link("self", pc(4, "")),
			link("root1", pc(1, "")),
		}},
		udftest.File{Name: "top", Data: []byte("top")},
		udftest.File{Name: "a/b.txt", Data: []byte("slash")},
		link("to-file", pc(5, "d"), pc(5, "f")),
		link("to-dir", pc(5, "d")),
		link("to-translated", pc(5, "a/b.txt")),
		link("abs", pc(2, ""), pc(5, "d"), pc(5, "f")),
		link("mid-root", pc(5, "d"), pc(2, ""), pc(5, "top")),
		link("escape", pc(3, ""), pc(5, "top")),
		link("root-escape", pc(2, ""), pc(3, "")),
		link("loop1", pc(5, "loop2")),
		link("loop2", pc(5, "loop1")),
		link("dangling", pc(5, "missing")),
		link("agreement", pc(1, "vol"), pc(5, "top")),
		link("through-file", pc(5, "top"), pc(5, "x")),
	}
	for i := range 40 {
		children = append(children, link("chain"+strconv.Itoa(i), pc(5, "chain"+strconv.Itoa(i+1))))
	}
	children = append(children, link("chain40", pc(5, "top")))
	fsys, _, _ := rootOf(t, children...)

	for name, want := range map[string]string{
		"to-file": "d/f", "to-dir": "d", "d/up": "../top", "d/self": ".", "d/root1": "/",
		"abs": "/d/f", "mid-root": "/top", "to-translated": translatedName, "loop1": "loop2",
	} {
		if got := readLinkTarget(t, fsys, name); got != want {
			t.Errorf("ReadLink(%q) = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"to-file": "file", "d/up": "top", "abs": "file", "mid-root": "top", "to-dir/f": "file",
		"to-dir/up": "top", "d/self/f": "file", "d/root1/top": "top", "to-translated": "slash",
		"chain1": "top", "d/self/self/up": "top",
	} {
		if got := fsRead(t, fsys, name); got != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
	// Lstat describes the link, Stat its target; both carry the name asked for.
	for _, name := range []string{"to-file", "to-dir", "d/up"} {
		li, err := fsys.Lstat(name)
		if err != nil {
			t.Fatal(err)
		}
		if li.Mode()&fs.ModeSymlink == 0 || li.Name() != path.Base(name) || li.Mode().Perm() != 0o555 {
			t.Errorf("Lstat(%q): %s %v", name, li.Name(), li.Mode())
		}
		si, err := fsys.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if si.Mode()&fs.ModeSymlink != 0 || si.Name() != path.Base(name) {
			t.Errorf("Stat(%q): %s %v", name, si.Name(), si.Mode())
		}
	}
	if fi, err := fsys.Stat("to-dir"); err != nil || !fi.IsDir() {
		t.Errorf("Stat(to-dir) = %v, %v", fi, err)
	}
	if fi, err := fsys.Lstat("to-dir/up"); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("Lstat through a link in the middle = %v, %v", fi, err)
	}
	if ents, err := fsys.ReadDir("to-dir"); err != nil || len(ents) != 4 {
		t.Errorf("ReadDir(to-dir) = %d entries, %v", len(ents), err)
	}

	for _, name := range []string{"escape", "root-escape", "dangling", "through-file", "to-file/x"} {
		_, err := fsys.Open(name)
		wantPathError(t, err, "open", name, fs.ErrNotExist)
	}
	for _, name := range []string{"chain0", "loop1"} {
		_, err := fsys.Stat(name)
		wantPathError(t, err, "stat", name, ErrCorrupt)
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("%s: %v, want a limit", name, err)
		}
		if _, err := fsys.Lstat(name); err != nil {
			t.Errorf("Lstat(%q): %v", name, err)
		}
	}
	_, err := fsys.Open("agreement")
	wantUnsupported(t, err, "pathname root subject to agreement")
	_, err = fsys.ReadLink("agreement")
	wantUnsupported(t, err, "pathname root subject to agreement")

	_, err = fsys.ReadLink("top")
	wantPathError(t, err, "readlink", "top", fs.ErrInvalid)
	_, err = fsys.ReadLink("missing")
	wantPathError(t, err, "readlink", "missing", fs.ErrNotExist)
}

func TestFS_SymlinkPathnameCorrupt(t *testing.T) {
	_, im, lay := rootOf(t, link("bad", pc(5, "x")), link("empty", pc(4, "")))
	// A reserved Component Type (ECMA-167 4/14.16.1.1).
	patchRetag(im, lay.Entries["bad"].Sector, feAD, []byte{6})
	// A pathname of length 0 (ECMA-167 4/8.7): Information Length and L_AD 0.
	n := lay.Entries["empty"].Sector
	patchRetag(im, n, feInfoLen, u64(0))
	patchRetag(im, n, feAD-4, u32(0))
	im.Patch(n, 10, []byte{byte(feAD - 16), 0})
	im.Retag(n, 0)
	fsys := mustOpen(t, im, im.Size())
	for _, name := range []string{"bad", "empty"} {
		_, err := fsys.ReadLink(name)
		wantPathError(t, err, "readlink", name, ErrCorrupt)
		_, err = fsys.Open(name)
		wantPathError(t, err, "open", name, ErrCorrupt)
	}
}

func TestFS_PathErrors(t *testing.T) {
	fsys, _, _ := rootOf(
		t,
		udftest.Dir{Name: "d", Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("x")}}},
		udftest.File{Name: "file", Data: []byte("x")},
	)
	for _, name := range []string{"", "/", "/d", "d/", "d//f", "./d", "d/./f", "d/../d", ".."} {
		_, err := fsys.Open(name)
		wantPathError(t, err, "open", name, fs.ErrInvalid)
		_, err = fsys.Stat(name)
		wantPathError(t, err, "stat", name, fs.ErrInvalid)
		_, err = fsys.Lstat(name)
		wantPathError(t, err, "lstat", name, fs.ErrInvalid)
		_, err = fsys.ReadDir(name)
		wantPathError(t, err, "readdir", name, fs.ErrInvalid)
		_, err = fsys.ReadFile(name)
		wantPathError(t, err, "readfile", name, fs.ErrInvalid)
		_, err = fsys.ReadLink(name)
		wantPathError(t, err, "readlink", name, fs.ErrInvalid)
	}
	for _, name := range []string{"missing", "d/missing", "file/x", "file/x/y", "D", "d/F", "\x00"} {
		_, err := fsys.Open(name)
		wantPathError(t, err, "open", name, fs.ErrNotExist)
		_, err = fsys.OpenFile(name)
		wantPathError(t, err, "open", name, fs.ErrNotExist)
		_, err = fsys.Stat(name)
		wantPathError(t, err, "stat", name, fs.ErrNotExist)
	}
	if f, _ := fsys.Open("missing"); f != nil {
		t.Errorf("Open of a missing file returns a non-nil fs.File %#v", f)
	}
	_, err := fsys.ReadDir("file")
	wantPathError(t, err, "readdir", "file", fs.ErrInvalid)
	_, err = fsys.ReadFile("d")
	wantPathError(t, err, "readfile", "d", fs.ErrInvalid)
	if b, err := fsys.ReadFile("d/f"); err != nil || string(b) != "x" {
		t.Errorf("ReadFile(d/f) = %q, %v", b, err)
	}
}

func TestFS_ReadDirSorted(t *testing.T) {
	fsys, _, _ := rootOf(
		t,
		udftest.File{Name: "b"}, udftest.Dir{Name: "c"}, udftest.File{Name: "a"},
		udftest.File{Name: "B"}, udftest.File{Name: "ä"},
	)
	ents, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if want := []string{"B", "a", "b", "c", "ä"}; !slices.Equal(got, want) {
		t.Errorf("ReadDir order %q, want %q", got, want)
	}
	if !ents[3].IsDir() || ents[3].Type() != fs.ModeDir || ents[0].IsDir() {
		t.Errorf("entry types %v %v", ents[3].Type(), ents[0].Type())
	}
	d, err := fsys.OpenFile(".")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fid, err := d.ReadDir(-1)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, e := range fid {
		got = append(got, e.Name())
	}
	if want := []string{"b", "c", "a", "B", "ä"}; !slices.Equal(got, want) {
		t.Errorf("File.ReadDir order %q, want FID order %q", got, want)
	}
}

func TestFS_RealTimeFile(t *testing.T) {
	fsys, _, _ := rootOf(t, udftest.File{Name: "rt", FileType: 249, Data: []byte("real time")})
	fi, err := fsys.Stat("rt")
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode() != fs.ModeIrregular|0o444 || fi.Size() != 9 || fi.Sys().(*EntryInfo).FileType != 249 {
		t.Errorf("Stat(rt): %v size %d", fi.Mode(), fi.Size())
	}
	f, err := fsys.OpenFile("rt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = f.Read(make([]byte, 4))
	wantPathError(t, err, "read", "rt", errors.ErrUnsupported)
	_, err = f.ReadAt(make([]byte, 4), 0)
	wantPathError(t, err, "read", "rt", errors.ErrUnsupported)
	_, err = fsys.ReadFile("rt")
	wantPathError(t, err, "readfile", "rt", errors.ErrUnsupported)
	wantUnsupported(t, err, "real-time file data")
}

func TestFS_RealTimeOptIn(t *testing.T) {
	_, im, _ := rootOf(t, udftest.File{Name: "rt", FileType: 249, Data: []byte("real time")})
	fsys, err := Open(im, im.Size(), ReadRealTimeFiles())
	if err != nil {
		t.Fatal(err)
	}
	got, err := fsys.ReadFile("rt")
	if err != nil || string(got) != "real time" {
		t.Fatalf("ReadFile = %q, %v", got, err)
	}
}

func TestFS_DeviceAndFIFOModes(t *testing.T) {
	fsys, _, _ := rootOf(
		t,
		udftest.File{Name: "block", FileType: 6},
		udftest.File{Name: "char", FileType: 7},
		udftest.File{Name: "fifo", FileType: 9},
		udftest.File{Name: "sock", FileType: 10},
		udftest.File{Name: "zero", FileType: 0, Data: []byte("bytes")},
	)
	ents, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]fs.FileMode{
		"block": fs.ModeDevice, "char": fs.ModeDevice | fs.ModeCharDevice,
		"fifo": fs.ModeNamedPipe, "sock": fs.ModeSocket, "zero": 0,
	}
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode() != want[e.Name()]|0o444 || e.Type() != want[e.Name()] {
			t.Errorf("%s: mode %v type %v, want %v", e.Name(), fi.Mode(), e.Type(), want[e.Name()])
		}
	}
	if got := fsRead(t, fsys, "zero"); got != "bytes" {
		t.Errorf("file type 0 holds %q", got)
	}
}

func TestFS_DirBitMismatch(t *testing.T) {
	// The Directory bit of a FID (ECMA-167 4/14.4.3) must agree with the
	// File Type of the entry it names (4/14.6.6).
	names := []string{"d", "f"}
	for _, c := range []struct {
		name  string
		chars byte
	}{{"d", 0}, {"f", 2}} {
		t.Run(c.name, func(t *testing.T) {
			_, im, lay := rootOf(t, udftest.Dir{Name: "d"}, udftest.File{Name: "f"})
			root := lay.Entries["."].DataSectors[0]
			off := rootFIDOffset(names, slices.Index(names, c.name))
			im.Patch(root, off+18, []byte{c.chars})
			im.Retag(root, off)
			fsys := mustOpen(t, im, im.Size())
			_, err := fsys.Stat(c.name)
			wantPathError(t, err, "stat", c.name, ErrCorrupt)
			if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.4.3" {
				t.Errorf("Section %q", ce.Section)
			}
			_, err = fsys.ReadDir(".")
			wantPathError(t, err, "readdir", ".", ErrCorrupt)
		})
	}
}

func TestFS_ForbiddenFileTypes(t *testing.T) {
	// File types never referenced by a directory (UDF 2.50 2.3.5.2) and
	// reserved ones (ECMA-167 4/14.6.6).
	for _, typ := range []byte{248, 250, 251, 252, 1, 13} {
		t.Run(strconv.Itoa(int(typ)), func(t *testing.T) {
			_, im, lay := rootOf(t, udftest.File{Name: "f"})
			patchRetag(im, lay.Entries["f"].Sector, feFileType, []byte{typ})
			fsys := mustOpen(t, im, im.Size())
			_, err := fsys.Stat("f")
			wantPathError(t, err, "stat", "f", ErrCorrupt)
		})
	}
}

func TestFS_RootNotDirectory(t *testing.T) {
	_, im, lay := rootOf(t)
	patchRetag(im, lay.Entries["."].Sector, feFileType, []byte{5})
	_, err := Open(im, im.Size())
	if ce := wantCorrupt(t, err); ce.Section != "ECMA-167 4/14.1.15" {
		t.Errorf("Section %q", ce.Section)
	}
}

func TestFS_OpenErrors(t *testing.T) {
	if _, err := Open(bytes.NewReader(make([]byte, 1<<20)), 1<<20); !errors.Is(err, ErrNotUDF) {
		t.Errorf("Open of zeros: %v, want ErrNotUDF", err)
	}
	if _, err := Open(bytes.NewReader(nil), -1); err == nil {
		t.Error("Open with a negative size succeeds")
	}
}

func TestFS_TruncatedFixture(t *testing.T) {
	const name = "dvd102_apple"
	full, im := openFixtureFS(t, name)
	// Cut 1 MiB into the data of the file recorded last: every file
	// recorded before it stays readable (design 6.2).
	l := expectedListing(t, name)
	var crossing string
	var start int64
	for _, e := range l.Entries {
		if e.Dir || e.Size < 2<<20 {
			continue
		}
		f, err := full.OpenFile(e.Path)
		if err != nil {
			t.Fatal(err)
		}
		if pos := f.e.ext[0].pos; pos > start {
			crossing, start = e.Path, pos
		}
		f.Close()
	}
	cut := start + 1<<20
	fsys := mustOpen(t, io.NewSectionReader(im, 0, cut), cut)
	if !fsys.vol.truncated {
		t.Fatal("the volume is not marked truncated")
	}
	inside := 0
	for _, e := range l.Entries {
		if e.Dir {
			if _, err := fsys.ReadDir(e.Path); err != nil {
				t.Errorf("ReadDir(%s): %v", e.Path, err)
			}
			continue
		}
		g, err := fsys.OpenFile(e.Path)
		if err != nil {
			t.Fatalf("%s: %v", e.Path, err)
		}
		if fi, _ := g.Stat(); fi.Size() != e.Size {
			t.Errorf("%s: size %d, want %d", e.Path, fi.Size(), e.Size)
		}
		end := int64(-1)
		if len(g.e.ext) > 0 {
			last := g.e.ext[len(g.e.ext)-1]
			end = last.pos + last.length
		}
		g.Close()
		if e.Size == 0 || end <= cut {
			inside++
			if e.Size <= fullHashLimit {
				if h := hashFile(t, fsys, e.Path, false); h != e.SHA256 {
					t.Errorf("%s: SHA-256 %s, want %s", e.Path, h, e.SHA256)
				}
			}
			continue
		}
		_, err = fsys.ReadFile(e.Path)
		wantPathError(t, err, "readfile", e.Path, io.ErrUnexpectedEOF)
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v does not match ErrCorrupt", e.Path, err)
		}
	}
	if inside < 10 || inside == len(l.Entries)-2 {
		t.Errorf("%d files lie inside the cut image", inside)
	}
	t.Logf("cut at byte %d inside %s: %d files inside", cut, crossing, inside)
	g, err := fsys.OpenFile(crossing)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if n, err := g.ReadAt(make([]byte, 1<<20), 0); n != 1<<20 || err != nil {
		t.Errorf("ReadAt of the part inside = %d, %v", n, err)
	}
	n, err := g.ReadAt(make([]byte, 4096), 1<<20-2048)
	if n != 2048 || !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, ErrCorrupt) {
		t.Errorf("ReadAt across the end = %d, %v", n, err)
	}
}

// eofAfter is a reader of the full size of r that reports io.EOF for every
// byte from off on.
type eofAfter struct {
	r   io.ReaderAt
	off int64
}

func (e eofAfter) ReadAt(p []byte, off int64) (int, error) {
	if off >= e.off {
		return 0, io.EOF
	}
	if off+int64(len(p)) > e.off {
		n, _ := e.r.ReadAt(p[:e.off-off], off)
		return n, io.EOF
	}
	return e.r.ReadAt(p, off)
}

func TestFS_ShortReaderRead(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "f", Size: 3 * sectorSize, Pattern: pattern},
	}}})
	data := int64(lay.Entries["f"].DataSectors[0]) * sectorSize
	fsys := mustOpen(t, eofAfter{im, data + sectorSize}, im.Size())
	f, err := fsys.OpenFile("f")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n, err := f.Read(make([]byte, sectorSize)); n != sectorSize || err != nil {
		t.Fatalf("Read of the first block = %d, %v", n, err)
	}
	_, err = io.ReadAll(f)
	wantPathError(t, err, "read", "f", io.ErrUnexpectedEOF)
	if !errors.Is(err, ErrCorrupt) {
		t.Errorf("%v does not match ErrCorrupt", err)
	}
}

// Byte positions in a File Identifier Descriptor (ECMA-167 figure 4/12):
// File Characteristics and the Logical Block Number of the ICB long_ad.
const (
	fidChars    = 18
	fidICBBlock = 20 + 4
)

// patchFID sets the File Characteristics of the FID at byte off of the
// data of directory dir in lay to chars (unless chars is negative) and its
// ICB to the block of the entry target (unless target is ""), and
// recomputes its tag.
func patchFID(im *udftest.Image, lay *udftest.Layout, dir string, off, chars int, target string) {
	n := lay.Entries[dir].DataSectors[0]
	if chars >= 0 {
		im.Patch(n, off+fidChars, []byte{byte(chars)})
	}
	if target != "" {
		im.Patch(n, off+fidICBBlock, u32(lay.Entries[target].Block))
	}
	im.Retag(n, off)
}

// walkAll walks fsys with fs.WalkDir and returns the error, failing the
// test if the walk visits more than limit entries.
func walkAll(t *testing.T, fsys fs.FS, limit int) error {
	t.Helper()
	visits := 0
	return fs.WalkDir(fsys, ".", func(_ string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		visits++
		if visits > limit {
			t.Fatalf("the walk visits more than %d entries", limit)
		}
		return nil
	})
}

// wantSection fails the test unless err is a *CorruptError at section.
func wantSection(t *testing.T, err error, section string) {
	t.Helper()
	if ce := wantCorrupt(t, err); ce.Section != section {
		t.Errorf("Section %q (%v), want %q", ce.Section, err, section)
	}
}

// wantSecondParent checks the image of hardLink whose directory b has no
// parent FID that names its parent: whichever of root/b and root/a/x is
// reached first reads, the other is a hard link to a directory (UDF 2.50
// 2.3.6.8), found by the directory parent map (design 6.5).
func wantSecondParent(t *testing.T, im *udftest.Image) {
	t.Helper()
	fsys := mustOpen(t, im, im.Size())
	if got := fsRead(t, fsys, "a/x/f"); got != "f" {
		t.Errorf("a/x/f holds %q", got)
	}
	_, err := fsys.ReadDir("b")
	wantPathError(t, err, "readdir", "b", ErrCorrupt)
	wantSection(t, err, "UDF 2.50 2.3.6.8")
	_, err = fsys.Stat("b/f")
	wantSection(t, err, "UDF 2.50 2.3.6.8")

	fsys = mustOpen(t, im, im.Size())
	if got := fsRead(t, fsys, "b/f"); got != "f" {
		t.Errorf("b/f holds %q", got)
	}
	_, err = fsys.Stat("a/x/f")
	wantSection(t, err, "UDF 2.50 2.3.6.8")
	// The walk lists b after a, so it meets b first through a/x.
	wantSection(t, walkAll(t, mustOpen(t, im, im.Size()), 10), "UDF 2.50 2.3.6.8")
}

func TestFS_DirectoryCycles(t *testing.T) {
	// A directory has one parent (ECMA-167 4/8.6) and no hard links (UDF
	// 2.50 2.3.6.8). Each case must end a walk promptly with ErrCorrupt.
	t.Run("root-self", func(t *testing.T) {
		_, im, lay := rootOf(t, udftest.Dir{Name: "a"}, udftest.File{Name: "f"})
		patchFID(im, lay, ".", rootFIDOffset([]string{"a"}, 0), -1, ".")
		fsys := mustOpen(t, im, im.Size())
		wantSection(t, walkAll(t, fsys, 10), "UDF 2.50 2.3.6.8")
		_, err := fsys.Stat("f")
		wantPathError(t, err, "stat", "f", ErrCorrupt)
	})
	t.Run("siblings", func(t *testing.T) {
		_, im, lay := rootOf(t, udftest.Dir{Name: "a"}, udftest.Dir{Name: "b"})
		patchFID(im, lay, ".", rootFIDOffset([]string{"a", "b"}, 1), -1, "a")
		fsys := mustOpen(t, im, im.Size())
		wantSection(t, walkAll(t, fsys, 10), "UDF 2.50 2.3.6.8")
	})
	// root/a/x names b, whose parent FID names the root.
	hardLink := func(t *testing.T) (*udftest.Image, *udftest.Layout) {
		_, im, lay := rootOf(
			t,
			udftest.Dir{Name: "a", Children: []udftest.Node{udftest.Dir{Name: "x"}}},
			udftest.Dir{Name: "b", Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("f")}}},
		)
		patchFID(im, lay, "a", rootFIDOffset([]string{"x"}, 0), -1, "b")
		return im, lay
	}
	t.Run("parent", func(t *testing.T) {
		im, _ := hardLink(t)
		fsys := mustOpen(t, im, im.Size())
		wantSection(t, walkAll(t, fsys, 10), "ECMA-167 4/8.6")
		_, err := fsys.ReadDir("a/x")
		wantPathError(t, err, "readdir", "a/x", ErrCorrupt)
		_, err = fsys.Stat("a/x/f")
		wantPathError(t, err, "stat", "a/x/f", ErrCorrupt)
		f := mustOpenFile(t, fsys, "a/x")
		defer f.Close()
		_, err = f.ReadDir(-1)
		wantPathError(t, err, "readdir", "a/x", ErrCorrupt)
		if _, err := fsys.ReadDir("b"); err != nil {
			t.Errorf("ReadDir(b) = %v", err)
		}
	})
	t.Run("no-parent-FID", func(t *testing.T) {
		// Without a parent FID (its Deleted bit set) the parent FID is not
		// checked (design 6.3); the directory parent map catches the hard
		// link when b is reached from its second parent.
		im, lay := hardLink(t)
		patchFID(im, lay, "b", 0, int(desc.FIDParent|desc.FIDDeleted|desc.FIDDirectory), "")
		wantSecondParent(t, im)
	})
	t.Run("self-parent", func(t *testing.T) {
		// A parent FID naming the directory itself (as winiso records it)
		// says nothing about the parent and is not checked (design 6.3);
		// the directory parent map catches the hard link.
		im, lay := hardLink(t)
		patchFID(im, lay, "b", 0, -1, "b")
		wantSecondParent(t, im)
	})
	t.Run("ancestor", func(t *testing.T) {
		// root/a/b/c names a; a has no parent FID, so only the path itself
		// shows the cycle: a directory twice on one path.
		_, im, lay := rootOf(t, udftest.Dir{Name: "a", Children: []udftest.Node{
			udftest.Dir{Name: "b", Children: []udftest.Node{udftest.Dir{Name: "c"}}},
		}})
		patchFID(im, lay, "a/b", rootFIDOffset([]string{"c"}, 0), -1, "a")
		patchFID(im, lay, "a", 0, int(desc.FIDParent|desc.FIDDeleted|desc.FIDDirectory), "")
		fsys := mustOpen(t, im, im.Size())
		err := walkAll(t, fsys, 10)
		wantSection(t, err, "ECMA-167 4/8.6")
		_, err = fsys.ReadDir("a/b/c")
		wantPathError(t, err, "readdir", "a/b/c", ErrCorrupt)
	})
}

func TestFS_FixtureParentFIDs(t *testing.T) {
	// Every directory of the four discs names the directory it is reached
	// from in its parent FID.
	for _, name := range fixtureNames {
		fsys, _ := openFixtureFS(t, name)
		if err := walkAll(t, fsys, 1000); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFS_LinkRules(t *testing.T) {
	t.Run("compression-254", func(t *testing.T) {
		// Compression IDs 254 and 255 are those of deleted FIDs only
		// (UDF 2.50 2.1.1, 2.3.4.2).
		for _, id := range []byte{254, 255} {
			_, im, lay := rootOf(t, udftest.File{Name: "xx"}, link("l", pc(5, "xx")))
			patchRetag(im, lay.Entries["l"].Sector, feAD+4, []byte{id})
			fsys := mustOpen(t, im, im.Size())
			_, err := fsys.ReadLink("l")
			wantPathError(t, err, "readlink", "l", ErrCorrupt)
			wantSection(t, err, "UDF 2.50 2.1.1")
			_, err = fsys.Open("l")
			wantSection(t, err, "UDF 2.50 2.1.1")
		}
	})
	t.Run("elements", func(t *testing.T) {
		// 400 "." components and the link itself: every hop adds 401
		// elements, so the 4096 elements of a lookup (design 9) run out
		// at hop 11, before the 40 hops do.
		comps := make([]udftest.PathComponent, 0, 401)
		for range 400 {
			comps = append(comps, pc(4, ""))
		}
		fsys, _, _ := rootOf(t, link("dots", append(comps, pc(5, "dots"))...))
		_, err := fsys.Stat("dots")
		wantPathError(t, err, "stat", "dots", ErrCorrupt)
		ce := wantCorrupt(t, err)
		if ce.Structure != "pathname" || ce.Section != "ECMA-167 4/8.7" || ce.Reason != "limit" {
			t.Errorf("%v, want a pathname limit at ECMA-167 4/8.7", err)
		}
	})
	t.Run("data", func(t *testing.T) {
		// A link whose pathname is longer than any lookup can resolve.
		fsys, _, _ := rootOf(t, udftest.File{
			Name: "big", FileType: 12, Size: maxPathname + 1,
			Sparse: []udftest.Range{{Off: 0, Len: maxPathname + 1}},
		})
		_, err := fsys.ReadLink("big")
		wantPathError(t, err, "readlink", "big", ErrCorrupt)
		ce := wantCorrupt(t, err)
		if ce.Structure != "pathname" || ce.Section != "ECMA-167 4/8.7" || ce.Reason != "limit" {
			t.Errorf("%v, want a pathname limit at ECMA-167 4/8.7", err)
		}
	})
	t.Run("parent-of-file", func(t *testing.T) {
		// "f/.." where f is a file does not resolve (POSIX: ENOTDIR).
		fsys, _, _ := rootOf(t, udftest.File{Name: "f"}, link("l", pc(5, "f"), pc(3, "")))
		_, err := fsys.Stat("l")
		wantPathError(t, err, "stat", "l", fs.ErrNotExist)
	})
}

func TestFS_ReadDirPartial(t *testing.T) {
	// The second entry fails the Directory bit check (ECMA-167 4/14.4.3):
	// ReadDir returns the first one with the error.
	names := []string{"a", "b", "c"}
	_, im, lay := rootOf(t, udftest.File{Name: "a"}, udftest.File{Name: "b"}, udftest.File{Name: "c"})
	patchFID(im, lay, ".", rootFIDOffset(names, 1), int(desc.FIDDirectory), "")
	fsys := mustOpen(t, im, im.Size())
	ents, err := fsys.ReadDir(".")
	wantPathError(t, err, "readdir", ".", ErrCorrupt)
	if len(ents) != 1 || ents[0].Name() != "a" {
		t.Errorf("FS.ReadDir returns %v with the error, want [a]", ents)
	}
	d := mustOpenFile(t, fsys, ".")
	defer d.Close()
	ents, err = d.ReadDir(-1)
	wantPathError(t, err, "readdir", ".", ErrCorrupt)
	if len(ents) != 1 || ents[0].Name() != "a" {
		t.Errorf("File.ReadDir returns %v with the error, want [a]", ents)
	}
}
