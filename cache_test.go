package udf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"path"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udftest"
)

// countingReader counts the ReadAt calls and bytes of r.
type countingReader struct {
	r            io.ReaderAt
	calls, bytes atomic.Int64
}

func (c *countingReader) ReadAt(p []byte, off int64) (int, error) {
	c.calls.Add(1)
	c.bytes.Add(int64(len(p)))
	return c.r.ReadAt(p, off)
}

// reset sets the counts to zero.
func (c *countingReader) reset() {
	c.calls.Store(0)
	c.bytes.Store(0)
}

func TestReadCounts_Imgburn(t *testing.T) {
	// The reads of typical operations on the bd250_imgburn fixture, cold
	// (a newly opened FS) and warm (the same operation again), for the
	// task report. Warm operations read nothing.
	im := openFixture(t, "bd250_imgburn")
	ops := []struct {
		name string
		run  func(*FS) error
	}{
		{"ReadDir(BDMV/STREAM)", func(f *FS) error { _, err := f.ReadDir("BDMV/STREAM"); return err }},
		{"Stat(BDMV/STREAM/00007.m2ts)", func(f *FS) error { _, err := f.Stat("BDMV/STREAM/00007.m2ts"); return err }},
		{"WalkDir(.)", func(f *FS) error {
			return fs.WalkDir(f, ".", func(_ string, _ fs.DirEntry, err error) error { return err })
		}},
	}
	for _, op := range ops {
		cr := &countingReader{r: im}
		fsys := mustOpen(t, cr, im.Size)
		cr.reset()
		if err := op.run(fsys); err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
		cold, coldBytes := cr.calls.Load(), cr.bytes.Load()
		cr.reset()
		if err := op.run(fsys); err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
		t.Logf("%s: cold %d ReadAt calls, %d bytes; warm %d calls, %d bytes",
			op.name, cold, coldBytes, cr.calls.Load(), cr.bytes.Load())
		if cr.calls.Load() != 0 {
			t.Errorf("%s: warm run issues %d reads, want 0", op.name, cr.calls.Load())
		}
	}
}

func TestLRU_EvictsOldest(t *testing.T) {
	c := newLRU[int, string](3)
	for i := range 4 {
		c.add(i, strconv.Itoa(i))
	}
	if c.len() != 3 {
		t.Fatalf("len %d, want 3", c.len())
	}
	if _, ok := c.get(0); ok {
		t.Error("0, the oldest, was not evicted")
	}
	for i := 1; i < 4; i++ {
		if v, ok := c.get(i); !ok || v != strconv.Itoa(i) {
			t.Errorf("get(%d) = %q, %v", i, v, ok)
		}
	}
}

func TestLRU_UpdateMovesToFront(t *testing.T) {
	c := newLRU[int, string](3)
	c.add(1, "a")
	c.add(2, "b")
	c.add(3, "c")
	c.add(1, "A") // update: 1 is now the newest, 2 the oldest
	if c.len() != 3 {
		t.Fatalf("len %d, want 3", c.len())
	}
	if v, _ := c.get(1); v != "A" {
		t.Errorf("get(1) = %q, want A", v)
	}
	c.get(2) // a get moves 2 to the front too: 3 is the oldest
	c.add(4, "d")
	if _, ok := c.get(3); ok {
		t.Error("3 was not evicted")
	}
	for _, k := range []int{1, 2, 4} {
		if _, ok := c.get(k); !ok {
			t.Errorf("%d was evicted", k)
		}
	}
}

func TestLRU_GetOrAdd(t *testing.T) {
	c := newLRU[int, string](2)
	if v, ok := c.getOrAdd(1, "a"); ok || v != "a" {
		t.Errorf("getOrAdd(1, a) = %q, %v on an empty cache", v, ok)
	}
	if v, ok := c.getOrAdd(1, "b"); !ok || v != "a" {
		t.Errorf("getOrAdd(1, b) = %q, %v, want the first value", v, ok)
	}
	c.add(2, "b")
	c.getOrAdd(1, "x") // 1 to the front: 2 is the oldest
	c.add(3, "c")
	if _, ok := c.get(2); ok {
		t.Error("2 was not evicted")
	}
}

func TestLRU_CapacityAtLeastOne(t *testing.T) {
	c := newLRU[int, int](0)
	c.add(1, 1)
	c.add(2, 2)
	if c.len() != 1 {
		t.Errorf("len %d, want 1", c.len())
	}
	if v, ok := c.get(2); !ok || v != 2 {
		t.Errorf("get(2) = %d, %v", v, ok)
	}
}

func TestWeightedLRU_DoesNotRetainOversizedItem(t *testing.T) {
	c := newWeightedLRU[int, int](4, 10, func(v int) int64 { return int64(v) })
	c.add(1, 11)
	if c.len() != 0 || c.weight() != 0 {
		t.Fatalf("oversized item retained: len %d, weight %d", c.len(), c.weight())
	}
	c.add(1, 5)
	c.add(1, 11)
	if _, ok := c.get(1); ok {
		t.Fatal("oversized replacement left the old value cached")
	}
}

func TestWeightedLRU_StaysWithinBudget(t *testing.T) {
	const budget int64 = 17
	c := newWeightedLRU[int, int](8, budget, func(v int) int64 { return int64(v) })
	for i := 1; i <= 1000; i++ {
		c.add(i, i%7+1)
		if got := c.weight(); got > budget {
			t.Fatalf("after item %d, weight %d exceeds budget %d", i, got, budget)
		}
	}
	ordered := newWeightedLRU[int, int](8, 10, func(v int) int64 { return int64(v) })
	ordered.add(1, 4)
	ordered.add(2, 4)
	ordered.get(1)
	ordered.add(3, 4)
	if _, ok := ordered.get(2); ok {
		t.Fatal("weighted cache did not evict the least recently used item")
	}
	if got := ordered.weight(); got > 10 {
		t.Fatalf("weighted LRU weight %d exceeds budget 10", got)
	}
}

func TestWeightedLRU_GetOrAddKeepsBudget(t *testing.T) {
	c := newWeightedLRU[int, int](8, 10, func(v int) int64 { return int64(v) })
	if v, ok := c.getOrAdd(1, 11); ok || v != 11 || c.len() != 0 {
		t.Fatalf("getOrAdd of an oversized value = %d, %v, len %d; want it returned, not retained", v, ok, c.len())
	}
	for i := range 100 {
		c.getOrAdd(i, i%4+3)
		if got := c.weight(); got > 10 {
			t.Fatalf("after getOrAdd %d, weight %d exceeds budget 10", i, got)
		}
	}
}

func TestCacheWeights_CoverSizes(t *testing.T) {
	// The weight constants are at least the sizes they stand for.
	sizes := []struct {
		name         string
		size, weight uintptr
	}{
		{"dirent", unsafe.Sizeof(dirent{}), direntWeight},
		{"extent", unsafe.Sizeof(extent{}), extentWeight},
		{"entry and node", unsafe.Sizeof(entry{}) + unsafe.Sizeof(lruNode[icbKey, *entry]{}), entryBaseWeight},
		{"directory and node", unsafe.Sizeof(directory{}) + unsafe.Sizeof(lruNode[icbKey, *directory]{}), dirBaseWeight},
	}
	for _, s := range sizes {
		if s.size > s.weight {
			t.Errorf("%s: %d bytes, weight %d", s.name, s.size, s.weight)
		}
	}

	e := &entry{ext: make([]extent, 3, 4), embedded: make([]byte, 100)}
	if got, want := entryWeight(e), int64(entryBaseWeight+4*extentWeight+100); got != want {
		t.Errorf("entryWeight = %d, want %d", got, want)
	}
	d := &directory{
		entries: []dirent{{name: "abc"}, {name: "de"}},
		byName:  map[string]int{"abc": 0, "de": 1, "decoded/name": 1},
		entry:   e,
	}
	want := int64(dirBaseWeight + 2*direntWeight + 3*nameIndexWeight + len("abc") + len("de") + len("decoded/name"))
	want += entryWeight(e)
	if got := directoryWeight(d); got != want {
		t.Errorf("directoryWeight = %d, want %d", got, want)
	}
}

func TestCacheKey_IncludesPartition(t *testing.T) {
	a := keyOf(desc.LBAddr{Block: 42, Partition: 1})
	b := keyOf(desc.LBAddr{Block: 42, Partition: 2})
	if a == b {
		t.Fatal("ICBs at the same block in different partitions have the same key")
	}
	c := newLRU[icbKey, int](2)
	c.add(a, 1)
	c.add(b, 2)
	if got, ok := c.get(a); !ok || got != 1 {
		t.Errorf("first partition lookup = %d, %v", got, ok)
	}
	if got, ok := c.get(b); !ok || got != 2 {
		t.Errorf("second partition lookup = %d, %v", got, ok)
	}
}

func TestLRU_Concurrent(t *testing.T) {
	// Run with the race detector: parallel adds and gets keep the bound.
	c := newLRU[int, int](64)
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			for i := range 5000 {
				k := (g*7 + i) % 200
				if v, ok := c.get(k); ok && v != k*k {
					t.Errorf("get(%d) = %d", k, v)
					return
				}
				c.add(k, k*k)
				c.getOrAdd(k+1, (k+1)*(k+1))
				if n := c.len(); n > 64 {
					t.Errorf("len %d over the capacity", n)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestStat_WarmUsesCache(t *testing.T) {
	r, name := deepImage(t)
	cr := &countingReader{r: r}
	fsys := mustOpen(t, cr, r.Size())
	if _, err := fsys.Stat(name); err != nil {
		t.Fatal(err)
	}
	if cr.calls.Load() == 0 {
		t.Fatal("the first Stat read nothing")
	}
	cr.reset()
	fi, err := fsys.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if n := cr.calls.Load(); n != 0 {
		t.Errorf("the second Stat issues %d reads, want 0", n)
	}
	if fi.Name() != "file.txt" || fi.Size() != 4 {
		t.Errorf("Stat = %q size %d", fi.Name(), fi.Size())
	}
}

func TestReadAt_NoAllocs(t *testing.T) {
	r := bigFileImage(t)
	f := openBig(t, r)
	defer f.Close()
	buf := make([]byte, benchChunk)
	off := int64(0)
	allocs := testing.AllocsPerRun(100, func() {
		if _, err := f.ReadAt(buf, off); err != nil {
			t.Fatal(err)
		}
		off += benchChunk + sectorSize // crosses extents now and then
	})
	if allocs != 0 {
		t.Errorf("%v allocations per 1 MiB ReadAt, want 0", allocs)
	}
	want := make([]byte, benchChunk)
	benchFill(off-benchChunk-sectorSize, want)
	if !bytes.Equal(buf, want) {
		t.Error("the last read returned other bytes than the file holds")
	}
}

// wideTree builds an image of 5050 directories (50 below the root with
// 100 each, every leaf holding a file) and opens it.
func wideTree(t *testing.T) *FS {
	t.Helper()
	var top []udftest.Node
	for i := range 50 {
		var kids []udftest.Node
		for j := range 100 {
			kids = append(kids, udftest.Dir{Name: "s" + strconv.Itoa(j), Children: []udftest.Node{
				udftest.File{Name: "f", Data: []byte("f")},
			}})
		}
		top = append(top, udftest.Dir{Name: "d" + strconv.Itoa(i), Children: kids})
	}
	fsys, _, _ := buildFS(t, udftest.Spec{Root: udftest.Dir{Children: top}})
	return fsys
}

func TestCaches_Bounded(t *testing.T) {
	fsys := wideTree(t)
	dirs := 0
	err := fs.WalkDir(fsys, ".", func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if dirs != 5051 {
		t.Fatalf("walked %d directories, want 5051", dirs)
	}
	for _, c := range []struct {
		name     string
		len, max int
	}{
		{"block", fsys.sp.blocks.len(), blockCacheBlocks},
		{"directory", fsys.dirs.len(), dirCacheEntries},
		{"entry", fsys.entries.len(), entryCacheEntries},
		{"directory parent", fsys.parents.len(), dirParentEntries},
	} {
		if c.len > c.max {
			t.Errorf("%s cache holds %d, limit %d", c.name, c.len, c.max)
		}
		if c.len == 0 {
			t.Errorf("%s cache is empty after a walk", c.name)
		}
	}
	// The walk read more of each than its limit, so each is full.
	if fsys.dirs.len() != dirCacheEntries || fsys.entries.len() != entryCacheEntries ||
		fsys.sp.blocks.len() != blockCacheBlocks {
		t.Errorf("caches not full: %d directories, %d entries, %d blocks",
			fsys.dirs.len(), fsys.entries.len(), fsys.sp.blocks.len())
	}
	if fsys.dirs.weight() > dirCacheBytes || fsys.entries.weight() > entryCacheBytes {
		t.Errorf("cache weights: directories %d/%d, entries %d/%d",
			fsys.dirs.weight(), dirCacheBytes, fsys.entries.weight(), entryCacheBytes)
	}
}

// walkSum walks fsys and returns each path with its mode, size and, for
// a regular file, the SHA-256 of its first and last 64 KiB (the fixture
// streams are gigabytes; their content is checked against 7-Zip by
// TestFS_ListingMatchesOracle).
func walkSum(fsys fs.FS) (map[string]string, error) {
	out := map[string]string{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		v := info.Mode().String() + " " + strconv.FormatInt(info.Size(), 10)
		if info.Mode().IsRegular() {
			f, err := fsys.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			ra := f.(io.ReaderAt)
			h := sha256.New()
			const piece = 64 << 10
			for _, off := range []int64{0, max(info.Size()-piece, 0)} {
				if _, err := io.Copy(h, io.NewSectionReader(ra, off, piece)); err != nil {
					return err
				}
			}
			v += " " + hex.EncodeToString(h.Sum(nil))
		}
		out[p] = v
		return nil
	})
	return out, err
}

func TestCaches_ParallelReaders(t *testing.T) {
	// Readers sharing one FS (and its caches) see what a reader of a newly
	// opened FS sees. Run with the race detector.
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			want, err := walkSum(mustOpen(t, im, im.Size))
			if err != nil {
				t.Fatal(err)
			}
			fsys := mustOpen(t, im, im.Size)
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					got, err := walkSum(fsys)
					if err != nil {
						t.Error(err)
						return
					}
					if !maps.Equal(got, want) {
						t.Error("a parallel walk differs from a sequential one")
					}
				})
			}
			wg.Wait()
		})
	}
}

func TestCaches_ErrorsNotCached(t *testing.T) {
	// A failed read is not cached: once the reader recovers, the same
	// operation succeeds, and a corrupt directory fails every time.
	im := openFixture(t, "bd250_imgburn")
	fr := &failingReader{r: im}
	fsys := mustOpen(t, fr, im.Size)
	fr.fail.Store(true)
	if _, err := fsys.ReadDir("BDMV/STREAM"); err == nil || errors.Is(err, ErrCorrupt) {
		t.Fatalf("ReadDir with a failing reader: %v, want the reader's error", err)
	}
	fr.fail.Store(false)
	if _, err := fsys.ReadDir("BDMV/STREAM"); err != nil {
		t.Fatalf("ReadDir after the reader recovered: %v", err)
	}

	_, im2, lay := rootOf(t, udftest.Dir{Name: "a"}, udftest.Dir{Name: "b"})
	patchFID(im2, lay, ".", rootFIDOffset([]string{"a", "b"}, 1), -1, "a")
	fsys2 := mustOpen(t, im2, im2.Size())
	for range 2 {
		_, err := fsys2.ReadDir(".")
		wantSection(t, err, "UDF 2.50 2.3.6.8")
	}
}

func TestBlockCache_FailedDescriptorReadIsRetried(t *testing.T) {
	im := openFixture(t, "bd250_imgburn")
	probe := mustOpen(t, im, im.Size)
	stream := imgBurnStream(t, probe)
	sector, err := probe.sp.sectorOf(stream.icb.Location.Partition, stream.icb.Location.Block)
	if err != nil {
		t.Fatal(err)
	}

	r := &failOnceAtReader{r: im, off: offsetOf(sector)}
	r.remaining.Store(true)
	fsys := mustOpen(t, r, im.Size)
	if _, err := fsys.Stat("BDMV/STREAM"); !errors.Is(err, errReader) {
		t.Fatalf("first Stat error = %v, want the one-shot reader error", err)
	}
	if r.failures.Load() != 1 {
		t.Fatalf("reader failed %d times, want 1", r.failures.Load())
	}
	if _, ok := fsys.sp.blocks.get(sector); ok {
		t.Fatal("failed descriptor sector was retained in the block cache")
	}
	if _, err := fsys.Stat("BDMV/STREAM"); err != nil {
		t.Fatalf("second Stat after the reader recovered: %v", err)
	}
}

func TestBlockCache_HitAfterEntryEviction(t *testing.T) {
	im := openFixture(t, "bd250_imgburn")
	cr := &countingReader{r: im}
	fsys := mustOpen(t, cr, im.Size)
	fsys.entries = newLRU[icbKey, *entry](1)
	fsys.dirs = newLRU[icbKey, *directory](1)

	stream := imgBurnStream(t, fsys)
	streamEntry, _, err := fsys.child(stream)
	if err != nil {
		t.Fatal(err)
	}
	streamDir, err := fsys.loadDir(streamEntry, stream.icb.Location)
	if err != nil {
		t.Fatal(err)
	}
	if len(streamDir.entries) == 0 {
		t.Fatal("BDMV/STREAM has no entries")
	}
	if _, _, err := fsys.child(streamDir.entries[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.loadDir(fsys.root, fsys.icb); err != nil {
		t.Fatal(err)
	}

	if _, ok := fsys.entries.get(keyOf(stream.icb.Location)); ok {
		t.Fatal("test precondition: the entry cache still holds BDMV/STREAM")
	}
	if _, ok := fsys.dirs.get(keyOf(stream.icb.Location)); ok {
		t.Fatal("test precondition: the directory cache still holds BDMV/STREAM")
	}
	cr.reset()
	if _, _, err := fsys.child(stream); err != nil {
		t.Fatal(err)
	}
	if got := cr.calls.Load(); got != 0 {
		t.Errorf("re-reading the evicted entry issued %d ReadAt calls, want a block-cache hit", got)
	}
}

func TestChild_DirectoryBitMismatchIgnoresDirectoryCache(t *testing.T) {
	// A FID without the Directory bit naming a directory held in the
	// directory cache is rejected exactly as on an FS whose cache is empty.
	fsys, _ := openFixtureFS(t, "bd250_imgburn")
	stream := imgBurnStream(t, fsys)
	streamEntry, _, err := fsys.child(stream)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.loadDir(streamEntry, stream.icb.Location); err != nil {
		t.Fatal(err)
	}
	if _, ok := fsys.dirs.get(keyOf(stream.icb.Location)); !ok {
		t.Fatal("test precondition: directory cache does not hold BDMV/STREAM")
	}
	bad := stream
	bad.isDir = false
	_, _, cachedErr := fsys.child(bad)

	cold, _ := openFixtureFS(t, "bd250_imgburn")
	coldBad := imgBurnStream(t, cold)
	if _, ok := cold.dirs.get(keyOf(coldBad.icb.Location)); ok {
		t.Fatal("test precondition: a new FS holds BDMV/STREAM in its directory cache")
	}
	coldBad.isDir = false
	_, _, coldErr := cold.child(coldBad)

	var ce *CorruptError
	if !errors.As(cachedErr, &ce) {
		t.Fatalf("FID without the Directory bit naming a cached directory: error %v, want a *CorruptError", cachedErr)
	}
	if coldErr == nil || cachedErr.Error() != coldErr.Error() {
		t.Fatalf("cached error %v, uncached error %v, want the same rejection", cachedErr, coldErr)
	}
}

// failingReader fails every read while fail is set.
type failingReader struct {
	r    io.ReaderAt
	fail atomic.Bool
}

// failOnceAtReader fails the first ReadAt of one exact sector, then delegates.
type failOnceAtReader struct {
	r         io.ReaderAt
	off       int64
	remaining atomic.Bool
	failures  atomic.Int32
}

func (f *failOnceAtReader) ReadAt(p []byte, off int64) (int, error) {
	if off == f.off && len(p) == sectorSize && f.remaining.CompareAndSwap(true, false) {
		f.failures.Add(1)
		return 0, errReader
	}
	return f.r.ReadAt(p, off)
}

// imgBurnStream returns the directory entry for BDMV/STREAM after loading
// only its parent directory, without reading STREAM's File Entry.
func imgBurnStream(t *testing.T, fsys *FS) dirent {
	t.Helper()
	root, err := fsys.loadDir(fsys.root, fsys.icb)
	if err != nil {
		t.Fatal(err)
	}
	bdmv, ok := root.lookup("BDMV")
	if !ok {
		t.Fatal("BDMV not found")
	}
	bdmvEntry, _, err := fsys.child(bdmv)
	if err != nil {
		t.Fatal(err)
	}
	bdmvDir, err := fsys.loadDir(bdmvEntry, bdmv.icb.Location)
	if err != nil {
		t.Fatal(err)
	}
	stream, ok := bdmvDir.lookup("STREAM")
	if !ok {
		t.Fatal("BDMV/STREAM not found")
	}
	return stream
}

var errReader = errors.New("reader failed")

func (f *failingReader) ReadAt(p []byte, off int64) (int, error) {
	if f.fail.Load() {
		return 0, errReader
	}
	return f.r.ReadAt(p, off)
}

func TestCaches_MirrorRepairUnchanged(t *testing.T) {
	// A damaged Metadata File block recovered through the mirror reads the
	// same with warm caches as cold, and a block damaged in both copies
	// fails the same way every time.
	spec := udftest.Spec{
		Metadata: true, DuplicateMetadata: true,
		Root: udftest.Dir{Children: []udftest.Node{
			udftest.Dir{Name: "d", Children: []udftest.Node{udftest.File{Name: "f", Data: []byte("data")}}},
		}},
	}
	_, im, lay := buildFS(t, spec)
	loc := lay.Entries["d"]
	if main := lay.PartitionSector(0, lay.MetadataExtentStart+loc.Block); main != loc.Sector {
		t.Fatalf("entry of d at sector %d, the Metadata File maps its block to %d", loc.Sector, main)
	}
	im.Patch(loc.Sector, 0, []byte{0xFF}) // the main copy of d's entry fails its tag checksum
	fsys := mustOpen(t, im, im.Size())
	for range 2 {
		if got := fsRead(t, fsys, "d/f"); got != "data" {
			t.Fatalf("d/f = %q", got)
		}
	}
	mirror := lay.PartitionSector(0, lay.MirrorExtentStart+loc.Block) // partition 0 is the physical one
	im.Patch(mirror, 0, []byte{0xFF})
	fsys = mustOpen(t, im, im.Size())
	for range 2 {
		_, err := fsys.Stat("d/f")
		wantSection(t, err, "UDF 2.50 2.2.13")
	}
}

func TestFS_DirectoryDAG(t *testing.T) {
	// 18 levels: each level L holds "a", the next level, and "b", whose
	// child "c" names that same next level, so the next level has two
	// parents (UDF 2.50 2.3.6.8; ECMA-167 4/8.6) and a walk would visit
	// 2^18 paths. Every parent FID names its own directory (design 3.3
	// quirk 8), so the parent FIDs say nothing; the directory parent map
	// must end the walk.
	const levels = 18
	leaf := udftest.Dir{Name: "a"}
	for range levels - 1 {
		leaf = udftest.Dir{Name: "a", Children: []udftest.Node{
			leaf,
			udftest.Dir{Name: "b", Children: []udftest.Node{udftest.Dir{Name: "c"}}},
		}}
	}
	root := udftest.Dir{Children: []udftest.Node{leaf, udftest.Dir{Name: "b", Children: []udftest.Node{udftest.Dir{Name: "c"}}}}}
	_, im, lay := buildFS(t, udftest.Spec{Root: root})
	p := "."
	for range levels {
		next := path.Join(p, "a")
		patchFID(im, lay, path.Join(p, "b"), rootFIDOffset([]string{"c"}, 0), -1, next)
		for _, d := range []string{p, path.Join(p, "b"), path.Join(p, "b", "c")} {
			patchFID(im, lay, d, 0, -1, d) // the parent FID names the directory itself
		}
		p = next
	}
	patchFID(im, lay, p, 0, -1, p)
	fsys := mustOpen(t, im, im.Size())
	start := time.Now()
	err := walkAll(t, fsys, 1000)
	wantSection(t, err, "UDF 2.50 2.3.6.8")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the walk took %v", d)
	}
}

func TestFS_DirectoryParentMapBound(t *testing.T) {
	// A full parent map forgets old directories and never reports an error
	// for a valid volume: winiso records self-naming parent FIDs, so every
	// directory goes through the map.
	for _, capacity := range []int{1, 2, 3} {
		fsys, _ := openFixtureFS(t, "bd250_winiso")
		fsys.parents = newLRU[icbKey, desc.LBAddr](capacity)
		if err := walkAll(t, fsys, 1000); err != nil {
			t.Errorf("capacity %d: %v", capacity, err)
		}
		if n := fsys.parents.len(); n != capacity {
			t.Errorf("capacity %d: map holds %d", capacity, n)
		}
	}
}

func TestLRU_MatchesModel(t *testing.T) {
	// Random operations against a plain list kept in recency order, most
	// recent first.
	const capacity = 5
	c := newLRU[int, int](capacity)
	type kv struct{ k, v int }
	var model []kv
	find := func(k int) int {
		return slices.IndexFunc(model, func(e kv) bool { return e.k == k })
	}
	touch := func(i int) {
		e := model[i]
		model = slices.Insert(slices.Delete(model, i, i+1), 0, e)
	}
	rng := rand.New(rand.NewPCG(3, 4))
	for step := range 20000 {
		k, v := rng.IntN(9), rng.IntN(1000)
		switch rng.IntN(3) {
		case 0:
			got, ok := c.get(k)
			i := find(k)
			if ok != (i >= 0) || ok && got != model[i].v {
				t.Fatalf("step %d: get(%d) = %d, %v; model %v", step, k, got, ok, model)
			}
			if ok {
				touch(i)
			}
		case 1:
			c.add(k, v)
			if i := find(k); i >= 0 {
				model[i].v = v
				touch(i)
			} else {
				model = slices.Insert(model, 0, kv{k, v})
				model = model[:min(len(model), capacity)]
			}
		default:
			got, ok := c.getOrAdd(k, v)
			i := find(k)
			if ok != (i >= 0) || ok && got != model[i].v || !ok && got != v {
				t.Fatalf("step %d: getOrAdd(%d, %d) = %d, %v; model %v", step, k, v, got, ok, model)
			}
			if ok {
				touch(i)
			} else {
				model = slices.Insert(model, 0, kv{k, v})
				model = model[:min(len(model), capacity)]
			}
		}
		if c.len() != len(model) {
			t.Fatalf("step %d: len %d, model %d", step, c.len(), len(model))
		}
	}
}
