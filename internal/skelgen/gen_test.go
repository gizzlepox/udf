package skelgen

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/gizzlepox/udf/internal/crc"
	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/udftest"
)

const ss = skel.SectorSize

// putTag writes a descriptor tag at b[0:16] with the given identifier over
// crcLen bytes after the tag.
func putTag(b []byte, id uint16, crcLen int) { putTagRaw(b, id, 3, 0, crcLen) }

// putTagRaw writes a tag with the given version and reserved byte and a
// matching checksum and CRC.
func putTagRaw(b []byte, id, version uint16, reserved byte, crcLen int) {
	binary.LittleEndian.PutUint16(b[0:], id)
	binary.LittleEndian.PutUint16(b[2:], version)
	b[5] = reserved
	binary.LittleEndian.PutUint16(b[10:], uint16(crcLen))
	binary.LittleEndian.PutUint16(b[8:], crc.Checksum(b[16:16+crcLen]))
	var sum byte
	for i := range 16 {
		if i != 4 {
			sum += b[i]
		}
	}
	b[4] = sum
}

// putFID writes a File Identifier Descriptor at b with a name of lfi bytes
// and returns its padded length. Its CRC length is the unpadded length minus
// 16 when short is set (the winiso habit), else the padded length minus 16.
func putFID(b []byte, lfi int, short bool) int {
	n := (38 + lfi + 3) &^ 3
	b[19] = byte(lfi)
	binary.LittleEndian.PutUint16(b[36:], 0)
	for i := range lfi {
		b[38+i] = byte('A' + i%26)
	}
	crcLen := n - 16
	if short {
		crcLen = 38 + lfi - 16
	}
	putTag(b, 257, crcLen)
	return n
}

func buildOf(t *testing.T, img []byte) (*skel.Image, Stats) {
	t.Helper()
	return buildFollow(t, img, 64)
}

// buildFollow runs Build with a chunk of 4 sectors, so chains cross chunks.
func buildFollow(t *testing.T, img []byte, follow int) (*skel.Image, Stats) {
	t.Helper()
	im, st, err := Build(bytes.NewReader(img), int64(len(img)), Options{MaxFollow: follow, ChunkSize: 4 * ss})
	if err != nil {
		t.Fatal(err)
	}
	return im, st
}

// base is an image of 300 sectors whose first 257 sectors are zero, so the
// classification rule of sectors 0 to 256 stays out of the way.
func base() []byte { return make([]byte, 300*ss) }

func sec(img []byte, s int) []byte { return img[s*ss : (s+1)*ss] }

func TestClassify_ValidTagStored(t *testing.T) {
	img := base()
	putTag(sec(img, 270), 261, 100) // File Entry
	im, st := buildOf(t, img)
	if im.Stored[270] == nil || !bytes.Equal(im.Stored[270], sec(img, 270)) {
		t.Fatal("valid tag not stored")
	}
	if st.Descriptors[261] != 1 || st.Stored != 1 {
		t.Errorf("stats %+v", st)
	}
}

func TestClassify_BadChecksumStamped(t *testing.T) {
	img := base()
	putTag(sec(img, 270), 261, 100)
	sec(img, 270)[4]++
	b := sec(img, 271)
	putTag(b, 261, 100)
	b[20] ^= 1 // CRC now wrong
	im, st := buildOf(t, img)
	if im.Stored[270] != nil || im.Stored[271] != nil {
		t.Fatal("bad tag stored")
	}
	if len(im.Stamps) != 1 || im.Stamps[0] != (skel.Run{Start: 270, Count: 2}) || st.Stamped != 2 {
		t.Errorf("stamps %v, stats %+v", im.Stamps, st)
	}
}

func TestClassify_ZeroSectorZero(t *testing.T) {
	img := base()
	sec(img, 280)[7] = 1
	sec(img, 282)[7] = 1
	im, st := buildOf(t, img)
	if len(im.Stored) != 0 || st.Zero != 298 || st.Stamped != 2 {
		t.Errorf("stats %+v", st)
	}
	if len(im.Stamps) != 2 {
		t.Errorf("stamps %v: a zero sector must split runs", im.Stamps)
	}
}

func TestClassify_LowSectorsStored(t *testing.T) {
	img := base()
	sec(img, 16)[1] = 'B' // VRS without a tag
	sec(img, 256)[0] = 9
	im, _ := buildOf(t, img)
	if im.Stored[16] == nil || im.Stored[256] == nil || im.Stored[0] != nil {
		t.Error("sectors 0 to 256 must be stored exactly when not zero")
	}
}

func TestClassify_FIDChainCrossingSector(t *testing.T) {
	img := base()
	dir := img[270*ss : 273*ss]
	off := 0
	for off < ss+200 { // FIDs run 200 bytes into sector 271
		off += putFID(dir[off:], 60, true)
	}
	// Sector 271 starts inside a FID, so it has no tag of its own and
	// would be stamped if the chain were not followed.
	sec(img, 272)[3] = 1 // file data after the directory
	im, _ := buildOf(t, img)
	if im.Stored[270] == nil || im.Stored[271] == nil {
		t.Fatal("FID chain crossing into sector 271 not stored")
	}
	if im.Stored[272] != nil {
		t.Error("sector after the chain stored")
	}
}

func TestClassify_FIDChainLimit(t *testing.T) {
	img := base()
	b := sec(img, 270)
	putFID(b, 200, false)
	// A FID claiming a huge Implementation Use field spans 32 sectors.
	binary.LittleEndian.PutUint16(b[36:], 65000)
	putTag(b, 257, 16)
	for s := 271; s < 299; s++ {
		sec(img, s)[0] = 1
	}
	im, _ := buildFollow(t, img, 3)
	if im.Stored[273] == nil || im.Stored[274] != nil {
		t.Errorf("MaxFollow 3: stored 271..273 only, got 273 %v 274 %v", im.Stored[273] != nil, im.Stored[274] != nil)
	}
}

func TestClassify_SBDBitmapStored(t *testing.T) {
	img := base()
	b := sec(img, 270)
	binary.LittleEndian.PutUint32(b[16:], 8*(2*ss))
	binary.LittleEndian.PutUint32(b[20:], 2*ss) // bitmap spills into 271 and 272
	putTag(b, 264, 8)
	sec(img, 271)[5] = 0xff
	sec(img, 273)[5] = 0xff
	im, _ := buildOf(t, img)
	if im.Stored[270] == nil || im.Stored[271] == nil || im.Stored[272] == nil {
		t.Fatal("bitmap sectors not stored")
	}
	if im.Stored[273] != nil {
		t.Error("sector after the bitmap stored")
	}
}

func TestNormalizeFIDCRCLength(t *testing.T) {
	buf := make([]byte, 2*ss)
	var offs []int
	off := 0
	for i, lfi := range []int{0, 5, 13, 21} {
		offs = append(offs, off)
		off += putFID(buf[off:], lfi, i != 1) // the second is already padded
	}
	orig := bytes.Clone(buf)
	end, changed := NormalizeFIDCRCLength(buf)
	if end != off || changed != 3 {
		t.Fatalf("end %d changed %d, want %d 3", end, changed, off)
	}
	for i, o := range offs {
		n := (38 + int(buf[o+19]) + 3) &^ 3
		if got := int(binary.LittleEndian.Uint16(buf[o+10:])); got != n-16 {
			t.Errorf("FID %d CRC length %d, want %d", i, got, n-16)
		}
		if !validTag(buf[o:]) {
			t.Errorf("FID %d tag invalid after normalisation", i)
		}
		for j := o; j < o+n; j++ {
			if j-o == 4 || j-o >= 8 && j-o < 12 {
				continue
			}
			if buf[j] != orig[j] {
				t.Errorf("FID %d byte %d changed", i, j-o)
			}
		}
	}
	if !bytes.Equal(buf[off:], orig[off:]) {
		t.Error("bytes after the chain changed")
	}
}

func TestParseSevenZipSLT(t *testing.T) {
	out, err := os.ReadFile("testdata/7z-slt-udf102.txt")
	if err != nil {
		t.Fatal(err)
	}
	version, entries := parseSLT(out)
	if !strings.HasPrefix(version, "7-Zip 26.00") {
		t.Errorf("version %q", version)
	}
	if len(entries) != 18 {
		t.Fatalf("%d entries, want 18", len(entries))
	}
	if e := entries[0]; e != (Entry{Path: "VIDEO_TS", Dir: true}) {
		t.Errorf("first %+v", e)
	}
	if e := entries[1]; e != (Entry{Path: "VIDEO_TS/VIDEO_TS.IFO", Size: 16384}) {
		t.Errorf("second %+v", e)
	}
	if e := entries[17]; e != (Entry{Path: "AUDIO_TS", Dir: true}) {
		t.Errorf("last %+v", e)
	}
	files := 0
	for _, e := range entries {
		if !e.Dir {
			files++
		}
	}
	if files != 16 {
		t.Errorf("%d files, want 16", files)
	}
}

func TestListing_RoundTrip(t *testing.T) {
	l := Listing{
		Fixture: "x", ImageSize: 4096, SevenZipVersion: "7-Zip 26.00 (x64)", Normalized: true,
		SevenZipStatus: StatusHeadersError,
		Entries: []Entry{
			{Path: "b/f", Size: 3, SHA256: "aa", WindowsSHA256: "bb"},
			{Path: "b", Dir: true},
			{Path: "a b", Size: 0, SHA256: "cc", WindowsSHA256: "dd"},
		},
	}
	var buf bytes.Buffer
	if err := l.Write(&buf); err != nil {
		t.Fatal(err)
	}
	want := "# fixture: x\n# image-size: 4096\n# 7z: 7-Zip 26.00 (x64)\n# normalized: fid-crc-length\n# 7z-status: headers-error\n" +
		"F\ta b\t0\tcc\tdd\nD\tb\nF\tb/f\t3\taa\tbb\n"
	if buf.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", buf.String(), want)
	}
	got, err := ParseListing(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fixture != "x" || got.ImageSize != 4096 || !got.Normalized || got.SevenZipVersion != l.SevenZipVersion || got.SevenZipStatus != l.SevenZipStatus || len(got.Entries) != 3 || got.Entries[2] != l.Entries[0] {
		t.Errorf("parsed %+v", got)
	}
}

// TestOracle_Synthetic runs the whole pipeline on images built by udftest:
// the skeleton's 7-Zip listing must equal the listing of the original image.
// It needs 7z and is skipped without it.
func TestOracle_Synthetic(t *testing.T) {
	sevenZip, err := exec.LookPath("7z")
	if err != nil {
		t.Skip("7z not on PATH")
	}
	big := func(off int64) byte { return byte(off*7 + off>>11 + 1) }
	tree := func(form int) udftest.Dir {
		return udftest.Dir{Children: []udftest.Node{
			udftest.Dir{Name: "VIDEO_TS", Children: []udftest.Node{
				udftest.File{Name: "A.IFO", Data: []byte("header"), Form: form},
				udftest.File{Name: "B.VOB", Size: 600*ss + 5, Pattern: big, Form: form},
			}},
			udftest.Dir{Name: "AUDIO_TS"},
			udftest.File{Name: "empty", Form: form},
		}}
	}
	for name, spec := range map[string]udftest.Spec{
		"udf102":   {Revision: 0x0102, Bridge: true, Root: tree(udftest.FormShort)},
		"udf250md": {Revision: 0x0250, Metadata: true, DuplicateMetadata: true, Root: tree(udftest.FormLong)},
	} {
		t.Run(name, func(t *testing.T) {
			img, _, err := udftest.Build(spec)
			if err != nil {
				t.Fatal(err)
			}
			orig := filepath.Join(t.TempDir(), "orig.udf")
			if err := img.WriteFile(orig); err != nil {
				t.Fatal(err)
			}
			want, err := SevenZipList(t.Context(), sevenZip, orig)
			if err != nil {
				t.Fatal(err)
			}
			sk, st, err := Build(img, img.Size(), Options{})
			if err != nil {
				t.Fatal(err)
			}
			if st.Stamped == 0 || len(sk.Stamps) == 0 {
				t.Fatalf("no stamped sectors: %+v", st)
			}
			l, err := Oracle(t.Context(), sk, sevenZip, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if l.Normalized || l.ImageSize != img.Size() || len(l.Entries) != len(want) {
				t.Fatalf("listing %+v, want %d entries", l, len(want))
			}
			for i, e := range l.Entries {
				w := want[i]
				if e.Path != w.Path || e.Dir != w.Dir || e.Size != w.Size {
					t.Errorf("entry %d %+v, want %+v", i, e, w)
				}
				if !e.Dir && (len(e.SHA256) != 64 || len(e.WindowsSHA256) != 64) {
					t.Errorf("%s: hashes missing", e.Path)
				}
			}
		})
	}
}

func TestClassify_TagFields(t *testing.T) {
	type tc struct {
		id, version uint16
		reserved    byte
		crcLen      int
		stored      bool
	}
	cases := []tc{
		{9, 2, 0, 400, true},
		{10, 2, 0, 400, false},
		{0, 2, 0, 400, false},
		{255, 3, 0, 400, false},
		{256, 3, 0, 400, true},
		{266, 3, 0, 400, true},
		{267, 3, 0, 400, false},
		{261, 1, 0, 400, false},
		{261, 4, 0, 400, false},
		{261, 3, 1, 400, false},
		{261, 3, 0, 2032, true},
	}
	img := base()
	for i, c := range cases {
		b := sec(img, 270+2*i)
		for j := 16; j < ss; j++ {
			b[j] = byte(j*7 + i)
		}
		putTagRaw(b, c.id, c.version, c.reserved, c.crcLen)
	}
	// A CRC length beyond one sector cannot be checked: not a tag.
	big := sec(img, 299)
	big[100] = 1
	putTagRaw(big, 261, 3, 0, 16)
	binary.LittleEndian.PutUint16(big[10:], 2033)
	big[4] = tagChecksum(big)
	im, _ := buildOf(t, img)
	for i, c := range cases {
		if got := im.Stored[uint64(270+2*i)] != nil; got != c.stored {
			t.Errorf("id %d version %d reserved %d crc length %d: stored %v, want %v",
				c.id, c.version, c.reserved, c.crcLen, got, c.stored)
		}
	}
	if im.Stored[299] != nil {
		t.Error("CRC length 2033 accepted")
	}
}

func TestClassify_FIDHeaderCrossingChunk(t *testing.T) {
	// Build reads 4 sectors per chunk, so sector 271 ends a chunk. A FID
	// starts at offset 2040 of 271: its header lies partly in 272 and is
	// only readable through the look-ahead sector.
	img := base()
	dir := img[271*ss : 274*ss]
	off := 0
	for off < 2040 {
		off += putFID(dir[off:], 2, true) // 40 bytes each
	}
	if off != 2040 {
		t.Fatalf("setup: offset %d", off)
	}
	for off < 2*ss+100 {
		off += putFID(dir[off:], 200, true) // 240 bytes each, crossing into 273
	}
	sec(img, 274)[9] = 1
	im, _ := buildOf(t, img)
	for _, s := range []uint64{271, 272, 273} {
		if im.Stored[s] == nil {
			t.Errorf("sector %d of the FID chain not stored", s)
		}
	}
	if im.Stored[274] != nil {
		t.Error("sector after the chain stored")
	}
}

func TestClassify_SBDExactSectors(t *testing.T) {
	img := base()
	b := sec(img, 270)
	binary.LittleEndian.PutUint32(b[20:], 2*ss-24) // descriptor ends at the end of 271
	putTag(b, 264, 8)
	sec(img, 271)[5] = 0xff
	sec(img, 272)[5] = 0xff
	im, _ := buildOf(t, img)
	if im.Stored[271] == nil || im.Stored[272] != nil {
		t.Errorf("stored 271 %v 272 %v, want true false", im.Stored[271] != nil, im.Stored[272] != nil)
	}
}

func TestNormalized_MultiSectorChains(t *testing.T) {
	img := base()
	// Chain 1 runs from 300 into 301; chain 2 sits in 305. Sector numbers
	// above 256 because sectors 0 to 256 are never FID sectors.
	img = append(img, make([]byte, 10*ss)...)
	var starts [][2]int
	off := 300 * ss
	for off < 301*ss+500 {
		starts = append(starts, [2]int{off, 0})
		off += putFID(img[off:], 21, true)
	}
	off = 305 * ss
	for range 3 {
		starts = append(starts, [2]int{off, 0})
		off += putFID(img[off:], 5, true)
	}
	im := &skel.Image{Size: int64(len(img)), Stored: map[uint64][]byte{}}
	for _, s := range []uint64{300, 301, 305} {
		im.Stored[s] = bytes.Clone(img[s*ss : (s+1)*ss])
	}
	orig := bytes.Clone(im.Stored[301])
	norm, changed := normalized(im)
	if changed != len(starts) {
		t.Errorf("changed %d, want %d", changed, len(starts))
	}
	if !bytes.Equal(im.Stored[301], orig) {
		t.Error("normalized modified the input image")
	}
	flat := make([]byte, len(img))
	for s, b := range norm.Stored {
		copy(flat[s*ss:], b)
	}
	for _, st := range starts {
		f := flat[st[0]:]
		n := fidLen(f)
		if int(binary.LittleEndian.Uint16(f[10:])) != n-16 || crc.Checksum(f[16:n]) != binary.LittleEndian.Uint16(f[8:]) || tagChecksum(f) != f[4] {
			t.Errorf("FID at %d not normalised", st[0])
		}
	}
}

// fake7z writes a shell script standing in for 7-Zip (shell builtins only). For `l` it prints a
// listing of one file "f" of 5 bytes; for `x` it streams xBytes bytes. The
// exit status and message of `l` depend on the image name: image.udf (the
// original) or image-normalized.udf.
func fake7z(t *testing.T, origExit, origMsg, normExit, normMsg string, xBytes int) (path, calls string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	script := `#!/bin/sh
last=""; for a in "$@"; do last="$a"; done
echo "$1 ${last##*/}" >> ` + calls + `
listing() {
	echo "7-Zip 26.00 (x64) : fake"
	echo "----------"
	echo "Path = f"
	echo "Folder = -"
	echo "Size = 5"
	echo
}
case "$1:${last##*/}" in
l:image.udf) listing; echo "` + origMsg + `"; exit ` + origExit + ` ;;
l:image-normalized.udf) listing; echo "` + normMsg + `"; exit ` + normExit + ` ;;
x:*) i=0; while [ $i -lt ` + strconv.Itoa(xBytes) + ` ]; do printf '\0'; i=$((i+1)); done; exit 0 ;;
esac
exit 7
`
	path = filepath.Join(dir, "7z")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, calls
}

const headersError = "ERRORS:\nHeaders Error\n\nWARNINGS:\nThere are data after the end of archive"

// fidImage is a small skeleton with one FID whose CRC length is short.
func fidImage(withFID bool) *skel.Image {
	img := base()
	if withFID {
		putFID(sec(img, 270), 5, true)
	}
	return &skel.Image{Size: int64(len(img)), Stored: map[uint64][]byte{270: bytes.Clone(sec(img, 270))}}
}

func readCalls(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOracle_StrictFirstListing(t *testing.T) {
	// Headers Error on the original image is a refusal; without FIDs to
	// normalise, Oracle fails and never retries.
	bin, calls := fake7z(t, "2", headersError, "0", "", 5)
	if _, err := Oracle(t.Context(), fidImage(false), bin, t.TempDir()); err == nil {
		t.Fatal("Headers Error on the original image accepted")
	}
	if got := readCalls(t, calls); got != "l image.udf\n" {
		t.Errorf("7z calls %q", got)
	}
}

func TestOracle_NormalizedHeadersError(t *testing.T) {
	bin, calls := fake7z(t, "2", "Unsupported feature", "2", headersError, 5)
	l, err := Oracle(t.Context(), fidImage(true), bin, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !l.Normalized || l.SevenZipStatus != StatusHeadersError || len(l.Entries) != 1 || l.Entries[0].Size != 5 {
		t.Errorf("listing %+v", l)
	}
	if got := readCalls(t, calls); got != "l image.udf\nl image-normalized.udf\nx image-normalized.udf\n" {
		t.Errorf("7z calls %q", got)
	}
}

func TestOracle_NormalizedOtherErrorFails(t *testing.T) {
	bin, _ := fake7z(t, "2", "Unsupported feature", "2", "Unsupported feature", 5)
	if _, err := Oracle(t.Context(), fidImage(true), bin, t.TempDir()); err == nil {
		t.Fatal("refusal of the normalised image accepted")
	}
}

func TestProbe_ListsWithoutHashing(t *testing.T) {
	bin, calls := fake7z(t, "2", "Unsupported feature", "2", headersError, 5)
	l, err := Probe(t.Context(), fidImage(true), bin, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !l.Normalized || l.SevenZipStatus != StatusHeadersError || len(l.Entries) != 1 || l.Entries[0].SHA256 != "" {
		t.Errorf("listing %+v", l)
	}
	if got := readCalls(t, calls); got != "l image.udf\nl image-normalized.udf\n" {
		t.Errorf("7z calls %q", got)
	}
	bin, _ = fake7z(t, "2", "Unsupported feature", "2", "Unsupported feature", 5)
	if _, err := Probe(t.Context(), fidImage(true), bin, t.TempDir()); err == nil {
		t.Fatal("refusal of the normalised image accepted")
	}
}

func TestOracle_CleanListing(t *testing.T) {
	bin, _ := fake7z(t, "0", "", "0", "", 5)
	l, err := Oracle(t.Context(), fidImage(true), bin, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if l.Normalized || l.SevenZipStatus != StatusOK {
		t.Errorf("listing %+v", l)
	}
}

func TestOracle_StreamLongerThanListing(t *testing.T) {
	bin, _ := fake7z(t, "0", "", "0", "", 6)
	if _, err := Oracle(t.Context(), fidImage(false), bin, t.TempDir()); err == nil {
		t.Fatal("bytes streamed past the listed files accepted")
	}
	bin, _ = fake7z(t, "0", "", "0", "", 4)
	if _, err := Oracle(t.Context(), fidImage(false), bin, t.TempDir()); err == nil {
		t.Fatal("stream shorter than the listed files accepted")
	}
}

// TestExpected_NoZeroFiles guards the stamp rule: every non-empty file of
// every committed listing has content, so a reader that maps a file onto the
// wrong sectors cannot match a hash of zeros. zeroContent lists the files
// whose content is all zero on the real disc (checked by extracting them
// with 7-Zip from the real image): three 77-sector menu VOBs of the Apple
// disc.
func TestExpected_NoZeroFiles(t *testing.T) {
	zeroContent := map[string]bool{
		"dvd102_apple:VIDEO_TS/VIDEO_TS.VOB": true,
		"dvd102_apple:VIDEO_TS/VTS_02_0.VOB": true,
		"dvd102_apple:VIDEO_TS/VTS_03_0.VOB": true,
	}
	paths, err := filepath.Glob("../../testdata/expected/*.txt")
	if err != nil || len(paths) != 4 {
		t.Fatalf("expected listings: %v %v", paths, err)
	}
	zeroWin := map[int64]string{}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		l, err := ParseListing(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range l.Entries {
			if e.Dir || e.Size == 0 || zeroContent[l.Fixture+":"+e.Path] {
				continue
			}
			h, ok := zeroWin[e.Size]
			if !ok {
				h = windowsHashOfZeros(e.Size)
				zeroWin[e.Size] = h
			}
			if e.WindowsSHA256 == h {
				t.Errorf("%s %s: sampled windows are all zero", l.Fixture, e.Path)
			}
		}
	}
}

func windowsHashOfZeros(size int64) string {
	h := sha256.New()
	zero := make([]byte, 1<<20)
	for _, w := range skel.Windows(size) {
		for n := w.Len; n > 0; {
			k := min(n, int64(len(zero)))
			h.Write(zero[:k])
			n -= k
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
