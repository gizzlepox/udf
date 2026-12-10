package udftest

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

// Allocation descriptor forms: the value of ICB Tag Flags bits 0 to 2
// (ECMA-167 4/14.6.8).
const (
	FormShort    = 0 // short_ad (4/14.14.1)
	FormLong     = 1 // long_ad (4/14.14.2)
	FormExt      = 2 // ext_ad (4/14.14.3)
	FormEmbedded = 3 // data recorded in the entry itself
)

// Identifiers recorded by Build.
const (
	VolumeID         = "UDFTEST" // PVD Volume Identifier (ECMA-167 3/10.1.4)
	VolumeSetID      = "0123456789ABCDEFUDFTEST"
	LogicalVolumeID  = "UDFTEST LV" // LVD and FSD Logical Volume Identifier
	FileSetID        = "UDFTEST FS" // FSD File Set Identifier (ECMA-167 4/14.1.12)
	ImplementationID = "*udftest"   // every Implementation Identifier
)

// DefaultTime is recorded wherever the Spec gives no time.
var DefaultTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// Volume layout of Build (sectors), see Build.
const (
	vrsStart        = 16
	mainVDSStart    = 32
	reserveVDSStart = 48
	vdsSectors      = 16 // UDF 2.50 2.2.3: at least 16 sectors per VDS extent
	lvidStart       = 64
	lvidSectors     = 4
	anchorSector    = 256
	partitionStart  = 288
	maxExtent       = 1<<30 - SectorSize // largest block multiple below 2^30 (4/14.14.1.1)
	metadataUnit    = 32                 // allocation and alignment unit (UDF 2.50 2.2.10)
)

// Spec declares an image for Build.
type Spec struct {
	Revision          uint16 // UDF revision, BCD; default 0x0250
	Metadata          bool   // add a metadata partition (requires Revision >= 0x0250)
	DuplicateMetadata bool   // mirror with its own allocation (UDF 2.50 2.2.10 flag bit 0)
	TagVersion        uint16 // default 2 below 0x0200, else 3
	// Bridge records CD001 descriptor headers (ECMA-119 types 1 and 255)
	// before BEA01. Only the 7 header bytes are written: the image is not a
	// conformant ISO 9660 volume.
	Bridge     bool
	ReserveVDS ReservePlace // where the reserve VDS goes
	Anchors    AnchorSet    // which anchors are written; 0 = Anchor256|AnchorN
	// MetadataExtents splits the recorded part of the Metadata File (and of
	// a duplicate mirror) into that many extents, each a multiple of 32
	// blocks, with 32 unused blocks between them; 0 or 1 = one extent.
	MetadataExtents int
	// MetadataNotAllocated appends an extent of type 2 (not allocated) of
	// that many blocks (rounded up to 32) to the Metadata and Mirror Files.
	MetadataNotAllocated uint32
	ExtraMaps            []RawMap  // appended raw partition maps (virtual, sparable, unknown)
	FileSets             []FileSet // default: one, FSN 0, with Root
	Root                 Dir       // root of the default file set when FileSets is empty
	Sectors              uint64    // image size; 0 = minimal that fits
}

// RawMap is a partition map recorded as given: Partition Map Type, then the
// Partition Map Length 2+len(Body), then Body (ECMA-167 3/10.7.1).
type RawMap struct {
	Type uint8
	Body []byte
}

// FileSet is one File Set Descriptor (ECMA-167 4/14.1) and its tree.
type FileSet struct {
	Number, DescNumber uint32
	Root               Dir
}

// Node is a Dir, File or Symlink (values or pointers).
type Node interface{ node() }

// Dir is a directory. Name, NameID and Hidden describe its FID in the parent
// (ignored for a root). Embedded records the FIDs inside the entry.
// FIDsPerBlockLimit > 0 starts at most that many FIDs in each logical block
// of the directory data and lets none cross a block boundary: the last FID
// of each block gets an Implementation Use field (a regid and zeros, ECMA-167
// 4/14.4.6, 4/14.4.7) that fills the block. With 0 FIDs are packed and
// cross block boundaries. Extended is rejected below revision 2.00.
type Dir struct {
	Name              string
	NameID            uint8 // CS0 Compression ID 8 or 16; 0 picks one
	Hidden            bool
	Children          []Node
	Embedded          bool
	FIDsPerBlockLimit int
	Extended          bool // Extended File Entry (UDF 2.00 and later)
	// ExtentBlocks > 0 records the directory data in extents of that many
	// blocks each (the last one shorter), with an unused block between
	// consecutive extents so they are not contiguous.
	ExtentBlocks int
}

// File is a file. Its content is Data, or, when Data is nil, Size bytes
// from Fill (bulk: fills p with the bytes at offset off) or Pattern (one
// byte per call), zeros when both are nil. Fill and Pattern data are
// computed on demand and cost no memory. Bytes inside Sparse ranges are not recorded
// and read as zero.
//
// NameBytes overrides the recorded File Identifier (Compression ID
// included). A Deleted file gets a FID with the Deleted bit and an all zero
// ICB (ECMA-167 4/14.4.5) and no entry. Form is one of the Form constants; on
// a metadata volume FormShort is recorded as FormLong, since short_ads of an
// entry in the metadata partition name the metadata partition (UDF 2.50
// 2.2.13). ExtentBytes is the length of each extent (rounded down to a block
// multiple; 0 means the largest, 2^30 minus 2048). Sparse ranges must start
// and end on block boundaries (or end at the end of the file) and are
// recorded as extents of SparseType 1 (allocated, blocks reserved) or 2 (not
// allocated, the default). AEDEvery > 0 records that many descriptors in the
// entry and in each Allocation Extent Descriptor, each followed by a
// descriptor of type 3 to the next AED when more remain. Strategy4096 > 0
// records that many superseded direct entries (size 0) before the current
// one in a strategy 4096 chain (UDF 2.50 6.6). Extended records Extended File
// Entries (rejected below revision 2.00). FileType defaults to 5;
// Permissions default to r--r--r--. Logical Blocks Recorded counts only
// the blocks of recorded extents (type 0, ECMA-167 4/14.9.11); blocks of
// allocated but unrecorded extents (type 1) are not counted.
type File struct {
	Name         string
	NameID       uint8
	NameBytes    []byte
	Hidden       bool
	Deleted      bool
	Data         []byte
	Size         int64
	Pattern      func(off int64) byte
	Fill         func(off int64, p []byte)
	Form         int
	ExtentBytes  int64
	Sparse       []Range
	SparseType   uint8
	AEDEvery     int
	Strategy4096 int
	Extended     bool
	FileType     uint8
	Permissions  uint32
	UID, GID     uint32
	ModTime      time.Time
	TZ           int
}

// Symlink is a symbolic link (file type 12) whose data is the pathname of
// Components (ECMA-167 4/8.7, 4/14.16), recorded embedded in its entry.
type Symlink struct {
	Name       string
	Components []PathComponent
}

// PathComponent is one Path Component (ECMA-167 4/14.16.1): Type 1 to 5;
// Name is recorded as CS0 for types 1 and 5.
type PathComponent struct {
	Type uint8
	Name string
}

// Range is a byte range of a file.
type Range struct{ Off, Len int64 }

func (Dir) node()     {}
func (File) node()    {}
func (Symlink) node() {}

// size returns the file size.
func (f *File) size() int64 {
	if f.Data != nil {
		return int64(len(f.Data))
	}
	return f.Size
}

// ByteAt returns the byte a reader must see at offset off of the file.
func (f *File) ByteAt(off int64) byte {
	var b [1]byte
	f.read(off, b[:])
	return b[0]
}

// read fills p with the bytes a reader must see from offset off (within
// the file): the data with sparse ranges zeroed.
func (f *File) read(off int64, p []byte) {
	switch {
	case f.Data != nil:
		copy(p, f.Data[off:])
	case f.Fill != nil:
		f.Fill(off, p)
	case f.Pattern != nil:
		for i := range p {
			p[i] = f.Pattern(off + int64(i))
		}
	default:
		clear(p)
	}
	end := off + int64(len(p))
	for _, r := range f.Sparse {
		from, to := max(r.Off, off), min(r.Off+r.Len, end)
		if from < to {
			clear(p[from-off : to-off])
		}
	}
}

// Content returns the bytes a reader must see: the data with sparse ranges
// zeroed.
func (f File) Content() []byte {
	b := make([]byte, f.size())
	f.read(0, b)
	return b
}

// WriteContent writes the bytes a reader must see to w in chunks, without
// holding the whole file in memory, and returns the file size.
func (f File) WriteContent(w io.Writer) (int64, error) {
	size := f.size()
	buf := make([]byte, min(size, 1<<20))
	for off := int64(0); off < size; {
		p := buf[:min(int64(len(buf)), size-off)]
		f.read(off, p)
		if _, err := w.Write(p); err != nil {
			return off, err
		}
		off += int64(len(p))
	}
	return size, nil
}

// ReservePlace says where Build records the reserve Volume Descriptor
// Sequence (ECMA-167 3/8.4.2.2).
type ReservePlace int

// Reserve VDS placements.
const (
	ReserveAuto ReservePlace = iota // ReserveHigh on metadata volumes, ReserveLow otherwise
	ReserveLow                      // sectors 48 to 63, as on DVDs
	ReserveHigh                     // 16 sectors right after the partition, as on BDs
	ReserveNone                     // none; the AVDP names the main VDS twice
)

// AnchorSet selects the Anchor Volume Descriptor Pointers (ECMA-167
// 3/8.4.2.1; UDF 2.50 2.2.3).
type AnchorSet uint8

// Anchor positions.
const (
	Anchor256  AnchorSet = 1 << iota // sector 256
	AnchorN256                       // sector N minus 256 (the image grows so it lies after the partition)
	AnchorN                          // the last sector N
)

// Run is an extent of the Metadata or Mirror File: physical partition
// blocks [Start, Start+Blocks).
type Run struct{ Start, Blocks uint32 }

// VDS gives the sectors of one Volume Descriptor Sequence.
type VDS struct{ PVD, IUVD, PD, LVD, USD, TD uint64 }

// Layout reports where Build put things. Blocks are partition relative:
// MetadataFile, MirrorFile, MetadataExtentStart and MirrorExtentStart in the
// physical partition, FSDBlock in the partition of the file set (the
// metadata partition when there is one).
type Layout struct {
	PartitionStart, PartitionLength        uint32
	MetadataFile, MirrorFile               uint32
	MetadataBlocks                         uint32 // length of the Metadata File in blocks
	MetadataExtentStart, MirrorExtentStart uint32
	FSDBlock                               uint32
	MetadataRuns, MirrorRuns               []Run // recorded extents, in order
	// Entries by path: "." for the root of the first file set, "a/b" below
	// it; the trees of FileSets[i] for i > 0 are prefixed "i:" (so "1:.").
	Entries         map[string]EntryLoc
	MainVDS         VDS
	ReserveVDS      VDS // zero when Spec.NoReserveVDS
	LVID            uint64
	Anchors         []uint64
	DataBlockStart  uint32 // first physical block of file data (metadata volumes)
	Files, Dirs     uint32 // counts recorded in the LVID (UDF 2.50 2.2.6.4)
	PartitionSector func(ref uint16, block uint32) uint64
}

// EntryLoc locates one entry. Partition, Block and Sector are those of the
// ICB the FID names. DataSectors has the first sector of every extent of
// the data in descriptor order (0 for not allocated extents); AEDSectors
// the sectors of the Allocation Extent Descriptors; Chain, for strategy
// 4096, the sectors of the direct entries in chain order (the last one is
// current; the Indirect or Terminal Entry follows each in the next block).
type EntryLoc struct {
	Partition   uint16
	Block       uint32
	Sector      uint64
	DataSectors []uint64
	AEDSectors  []uint64
	Chain       []uint64
}

// space is where a block is allocated.
type space uint8

const (
	spData space = iota // physical partition (file data, or everything without a metadata partition)
	spMeta              // metadata partition
)

type addr struct {
	sp space
	n  uint32
}

type kind uint8

const (
	kDir kind = iota
	kFile
	kLink
)

type extent struct {
	off, length int64
	typ         uint8
	at          addr // valid for types 0 and 1
}

type pnode struct {
	path   string
	kind   kind
	dir    *Dir
	file   *File
	link   *Symlink
	parent *pnode
	kids   []*pnode

	name     []byte // recorded File Identifier
	chars    uint8  // FID File Characteristics
	deleted  bool
	uniqueID uint64

	icb     addr
	icbLen  uint32
	chain   []addr // strategy 4096 direct entries
	form    int
	ext     bool // Extended File Entry
	data    []byte
	dataLen int64
	dataAt  []addr // directory data extents
	chunk   int64  // directory data bytes per extent
	lius    []int  // directory: L_IU of each FID (parent first)
	exts    []extent
	aeds    []addr
	perAED  int
}

type builder struct {
	s        Spec
	ver      uint16
	meta     bool
	dup      bool
	metaNext uint32
	dataNext uint32
	nextUID  uint64
	files    uint32
	dirs     uint32
	roots    []*pnode
	fsds     []addr
	fsdTD    addr

	partLen, metaLen, metaRec, metaFE, mirrorFE, dataBase uint32
	metaRuns, mirrorRuns                                  []Run
	reserveAt, last                                       uint64
	anchors                                               []uint64

	im *Image
}

// Build lays out: VRS at 16, AVDP at 256 and N, main VDS at 32, LVID at 64,
// partition from 288, the reserve VDS at 48 or in the 16 sectors after the
// partition (Spec.ReserveVDS), then N. The metadata file entry (if any) is
// at the start of the partition with its extent from block 32, file data
// after it, the mirror extent and mirror entry at its end. With the reserve
// VDS after the partition the end anchor follows it directly, as on BDs;
// 7-Zip relies on that to find the end anchor. It returns the image and a
// Layout for tests.
func Build(s Spec) (*Image, *Layout, error) {
	if s.Revision == 0 {
		s.Revision = 0x0250
	}
	b := &builder{s: s, ver: s.TagVersion, meta: s.Metadata, dup: s.DuplicateMetadata, nextUID: 16}
	if b.ver == 0 {
		b.ver = 3
		if s.Revision < 0x0200 {
			b.ver = 2
		}
	}
	if s.Metadata && s.Revision < 0x0250 {
		return nil, nil, fmt.Errorf("udftest: metadata partition needs revision 2.50, have %#04x", s.Revision)
	}
	if s.DuplicateMetadata && !s.Metadata {
		return nil, nil, errors.New("udftest: DuplicateMetadata without Metadata")
	}
	sets := s.FileSets
	if len(sets) == 0 {
		sets = []FileSet{{Root: s.Root}}
	}
	if err := b.plan(sets); err != nil {
		return nil, nil, err
	}
	if err := b.place(); err != nil {
		return nil, nil, err
	}
	lay := b.encode(sets)
	return b.im, lay, nil
}

// alloc allocates n consecutive blocks.
func (b *builder) alloc(sp space, n uint32) addr {
	if sp == spMeta && b.meta {
		a := addr{spMeta, b.metaNext}
		b.metaNext += n
		return a
	}
	a := addr{spData, b.dataNext}
	b.dataNext += n
	return a
}

func blocks(n int64) uint32 { return uint32((n + SectorSize - 1) / SectorSize) }

// roundUnit rounds n up to a multiple of the metadata allocation unit.
func roundUnit(n uint32) uint32 { return (n + metadataUnit - 1) / metadataUnit * metadataUnit }

func pad4(n int) int { return (n + 3) &^ 3 }

func entryHeader(ext bool) int {
	if ext {
		return 216
	}
	return 176
}

func adSize(form int) int {
	switch form {
	case FormLong:
		return 16
	case FormExt:
		return 20
	default:
		return 8
	}
}

// plan walks the file sets in order and allocates every block, without
// knowing yet where the partitions start.
func (b *builder) plan(sets []FileSet) error {
	for range sets {
		b.fsds = append(b.fsds, b.alloc(spMeta, 1))
	}
	b.fsdTD = b.alloc(spMeta, 1)
	for i := range sets {
		prefix := ""
		if i > 0 {
			prefix = fmt.Sprintf("%d:", i)
		}
		root := &pnode{path: prefix + ".", kind: kDir, dir: &sets[i].Root}
		if i == 0 {
			root.uniqueID = 0
		} else {
			root.uniqueID = b.uid()
		}
		root.parent = root
		b.dirs++
		if err := b.planDir(root, prefix); err != nil {
			return err
		}
		b.roots = append(b.roots, root)
	}
	return nil
}

func (b *builder) uid() uint64 {
	u := b.nextUID
	b.nextUID++
	return u
}

func (b *builder) planDir(n *pnode, prefix string) error {
	d := n.dir
	if d.Extended && b.s.Revision < 0x0200 {
		return fmt.Errorf("udftest: %s: Extended File Entry needs revision 2.00", n.path)
	}
	n.ext = d.Extended
	n.icb = b.alloc(spMeta, 1)
	n.icbLen = SectorSize
	base := prefix
	if n.path != prefix+"." {
		base = n.path + "/"
	}
	for _, c := range d.Children {
		k, err := b.newChild(n, c, base)
		if err != nil {
			return err
		}
		n.kids = append(n.kids, k)
	}
	// FID sizes: the parent FID, then one per child (4/14.4.9).
	sizes := []int{pad4(38)}
	for _, k := range n.kids {
		sizes = append(sizes, pad4(38+len(k.name)))
	}
	n.lius, n.dataLen = fidLayout(sizes, d.FIDsPerBlockLimit)
	if d.Embedded {
		n.form = FormEmbedded
		if entryHeader(n.ext)+int(n.dataLen) > SectorSize {
			return fmt.Errorf("udftest: %s: %d bytes of FIDs do not fit in the entry", n.path, n.dataLen)
		}
	} else {
		n.form = FormShort
		n.chunk = maxExtent
		if d.ExtentBlocks > 0 {
			n.chunk = min(int64(d.ExtentBlocks)*SectorSize, maxExtent)
		}
		for off := int64(0); off < n.dataLen; off += n.chunk {
			if off > 0 {
				b.alloc(spMeta, 1) // gap: extents are not contiguous
			}
			n.dataAt = append(n.dataAt, b.alloc(spMeta, blocks(min(n.chunk, n.dataLen-off))))
		}
	}
	for _, k := range n.kids {
		var err error
		switch k.kind {
		case kDir:
			err = b.planDir(k, prefix)
		case kFile:
			err = b.planFile(k)
		case kLink:
			err = b.planLink(k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// fidLayout returns the L_IU of each FID and the directory data length.
func fidLayout(sizes []int, limit int) (lius []int, total int64) {
	lius = make([]int, len(sizes))
	if limit <= 0 {
		for _, s := range sizes {
			total += int64(s)
		}
		return lius, total
	}
	off := int64(0)
	for i := 0; i < len(sizes); {
		j, used := i, 0
		for j < len(sizes) && j-i < limit && used+sizes[j] <= SectorSize {
			used += sizes[j]
			j++
		}
		if j == i { // cannot happen for FIDs of at most 38+255+3 bytes
			used, j = sizes[i], i+1
		}
		if j == len(sizes) {
			return lius, off + int64(used)
		}
		// A gap below 32 bytes cannot hold the regid of a non-empty
		// Implementation Use (4/14.4.7): move a FID to the next block.
		for gap := SectorSize - used; gap > 0 && gap < 32 && j-i > 1; gap = SectorSize - used {
			j--
			used -= sizes[j]
		}
		lius[j-1] = SectorSize - used
		off += SectorSize
		i = j
	}
	return lius, off
}

func (b *builder) newChild(parent *pnode, c Node, base string) (*pnode, error) {
	var k *pnode
	var name string
	var id uint8
	switch c := c.(type) {
	case Dir:
		k = &pnode{kind: kDir, dir: &c, chars: 2}
		name, id = c.Name, c.NameID
		if c.Hidden {
			k.chars |= 1
		}
	case *Dir:
		return b.newChild(parent, *c, base)
	case File:
		k = &pnode{kind: kFile, file: &c}
		name, id = c.Name, c.NameID
		if c.Hidden {
			k.chars |= 1
		}
		if c.Deleted {
			k.chars |= 4
			k.deleted = true
		}
		if c.NameBytes != nil {
			k.name = slices.Clone(c.NameBytes)
		}
	case *File:
		return b.newChild(parent, *c, base)
	case Symlink:
		k = &pnode{kind: kLink, link: &c}
		name = c.Name
	case *Symlink:
		return b.newChild(parent, *c, base)
	default:
		return nil, fmt.Errorf("udftest: unknown node type %T", c)
	}
	if k.name == nil {
		k.name = CS0(name, id)
	}
	if len(k.name) > 255 {
		return nil, fmt.Errorf("udftest: name %q longer than 255 bytes", name)
	}
	k.parent = parent
	k.path = base + name
	if c, ok := c.(File); ok && c.NameBytes != nil {
		k.path = base + string(c.NameBytes) // raw bytes, so overrides never collide
	}
	if !k.deleted {
		k.uniqueID = b.uid()
		if k.kind == kDir {
			b.dirs++
		} else {
			b.files++
		}
	}
	return k, nil
}

func (b *builder) planLink(n *pnode) error {
	var data []byte
	for _, c := range n.link.Components {
		var id []byte
		if c.Type == 1 && c.Name != "" || c.Type == 5 {
			id = CS0(c.Name, 0)
		}
		pc := make([]byte, 4, 4+len(id))
		pc[0] = c.Type
		pc[1] = byte(len(id))
		data = append(data, append(pc, id...)...)
	}
	if entryHeader(false)+len(data) > SectorSize {
		return fmt.Errorf("udftest: %s: pathname does not fit in the entry", n.path)
	}
	n.data, n.dataLen, n.form = data, int64(len(data)), FormEmbedded
	n.icb = b.alloc(spMeta, 1)
	n.icbLen = SectorSize
	return nil
}

func (b *builder) planFile(n *pnode) error {
	f := n.file
	if n.deleted {
		return nil
	}
	if f.Extended && b.s.Revision < 0x0200 {
		return fmt.Errorf("udftest: %s: Extended File Entry needs revision 2.00", n.path)
	}
	n.ext = f.Extended
	n.form = f.Form
	if n.form == FormShort && b.meta {
		n.form = FormLong
	}
	if n.form < FormShort || n.form > FormEmbedded {
		return fmt.Errorf("udftest: %s: form %d", n.path, n.form)
	}
	size := f.size()
	if n.form == FormEmbedded {
		if len(f.Sparse) > 0 || f.AEDEvery > 0 {
			return fmt.Errorf("udftest: %s: embedded data cannot be sparse or use AEDs", n.path)
		}
		if int64(entryHeader(n.ext))+size > SectorSize {
			return fmt.Errorf("udftest: %s: %d bytes do not fit in the entry", n.path, size)
		}
		n.data, n.dataLen = f.Content(), size
	}
	// ICB: one block, or for strategy 4096 two blocks (direct entry and
	// Indirect or Terminal Entry) per ICB in the chain.
	if f.Strategy4096 > 0 {
		k := f.Strategy4096 + 1
		first := b.alloc(spMeta, uint32(2*k))
		for i := range k {
			n.chain = append(n.chain, addr{first.sp, first.n + uint32(2*i)})
		}
		n.icb = first
		n.icbLen = 2 * SectorSize
	} else {
		n.icb = b.alloc(spMeta, 1)
		n.icbLen = SectorSize
	}
	if n.form == FormEmbedded {
		return nil
	}
	exts, err := fileExtents(f, size)
	if err != nil {
		return fmt.Errorf("udftest: %s: %w", n.path, err)
	}
	for i := range exts {
		if exts[i].typ != 2 {
			exts[i].at = b.alloc(spData, blocks(exts[i].length))
		}
	}
	n.exts = exts
	// Descriptors and AEDs.
	sz := adSize(n.form)
	hdr := entryHeader(n.ext)
	if f.AEDEvery > 0 {
		k := f.AEDEvery
		if hdr+(k+1)*sz > SectorSize || 24+(k+1)*sz > SectorSize {
			return fmt.Errorf("udftest: %s: AEDEvery %d does not fit in a block", n.path, k)
		}
		n.perAED = k
		for rest := len(exts) - k; rest > 0; rest -= k {
			n.aeds = append(n.aeds, b.alloc(spMeta, 1))
		}
	} else if hdr+len(exts)*sz > SectorSize {
		return fmt.Errorf("udftest: %s: %d descriptors do not fit in the entry; set AEDEvery", n.path, len(exts))
	}
	return nil
}

// fileExtents splits the file into recorded extents and sparse extents of
// at most ExtentBytes each.
func fileExtents(f *File, size int64) ([]extent, error) {
	step := f.ExtentBytes
	if step <= 0 || step > maxExtent {
		step = maxExtent
	}
	step = max(step/SectorSize*SectorSize, SectorSize)
	typ := f.SparseType
	if typ == 0 {
		typ = 2
	}
	if typ != 1 && typ != 2 {
		return nil, fmt.Errorf("sparse type %d", typ)
	}
	sparse := slices.Clone(f.Sparse)
	slices.SortFunc(sparse, func(a, b Range) int { return int(a.Off - b.Off) })
	var exts []extent
	add := func(from, to int64, t uint8) {
		for from < to {
			n := min(step, to-from)
			exts = append(exts, extent{off: from, length: n, typ: t})
			from += n
		}
	}
	pos := int64(0)
	for _, r := range sparse {
		end := r.Off + r.Len
		if r.Len <= 0 || r.Off < pos || end > size {
			return nil, fmt.Errorf("sparse range %+v overlaps or exceeds the file", r)
		}
		if r.Off%SectorSize != 0 || end%SectorSize != 0 && end != size {
			return nil, fmt.Errorf("sparse range %+v not on block boundaries", r)
		}
		add(pos, r.Off, 0)
		add(r.Off, end, typ)
		pos = end
	}
	add(pos, size, 0)
	return exts, nil
}

// place fixes the partition layout once all blocks are counted.
func (b *builder) place() error {
	high := b.s.ReserveVDS == ReserveHigh || b.s.ReserveVDS == ReserveAuto && b.meta
	anchors := b.s.Anchors
	if anchors == 0 {
		anchors = Anchor256 | AnchorN
	}
	var minLen, span uint32
	if !b.meta {
		minLen = max(b.dataNext, 1)
	} else {
		// Metadata File extents from block 32, 32 blocks apart.
		b.metaRec = roundUnit(max(b.metaNext, 1))
		k := uint32(max(b.s.MetadataExtents, 1))
		per := roundUnit((b.metaRec + k - 1) / k)
		pos := uint32(metadataUnit)
		for left := b.metaRec; left > 0; {
			n := min(per, left)
			b.metaRuns = append(b.metaRuns, Run{pos, n})
			pos += n + metadataUnit
			left -= n
		}
		b.dataBase = pos - metadataUnit
		span = b.dataBase - metadataUnit
		b.metaLen = b.metaRec + roundUnit(b.s.MetadataNotAllocated)
		dataEnd := b.dataBase + b.dataNext
		minLen = dataEnd + 1
		if b.dup {
			minLen = roundUnit(dataEnd) + span + 1
		}
	}
	// After the partition: the reserve VDS (ReserveHigh), then the anchor
	// at N minus 256 (if any), then N.
	tail := uint64(0)
	if high {
		tail = vdsSectors
	}
	if anchors&AnchorN256 != 0 {
		tail += 256
	}
	b.partLen = minLen
	b.last = partitionStart + uint64(minLen) + tail
	if b.s.Sectors > 0 {
		if b.s.Sectors < b.last+1 {
			return fmt.Errorf("udftest: %d sectors do not hold the image", b.s.Sectors)
		}
		b.last = b.s.Sectors - 1
		b.partLen = uint32(b.last - tail - partitionStart)
	}
	partEnd := partitionStart + uint64(b.partLen)
	switch {
	case b.s.ReserveVDS == ReserveNone:
	case high:
		b.reserveAt = partEnd
	default:
		b.reserveAt = reserveVDSStart
	}
	if anchors&Anchor256 != 0 {
		b.anchors = append(b.anchors, anchorSector)
	}
	if anchors&AnchorN256 != 0 {
		b.anchors = append(b.anchors, b.last-256)
	}
	if anchors&AnchorN != 0 {
		b.anchors = append(b.anchors, b.last)
	}
	if b.meta {
		b.mirrorFE = b.partLen - 1
		b.mirrorRuns = b.metaRuns
		if b.dup {
			shift := (b.mirrorFE-span)/metadataUnit*metadataUnit - metadataUnit
			b.mirrorRuns = nil
			for _, r := range b.metaRuns {
				b.mirrorRuns = append(b.mirrorRuns, Run{r.Start + shift, r.Blocks})
			}
		}
	}
	return nil
}

func (b *builder) ref(a addr) uint16 {
	if a.sp == spMeta {
		return 1
	}
	return 0
}

// block is the partition relative block number of a (the metadata block
// for the metadata partition, 4/7.2.8 and UDF 2.50 2.3.10 NOTE).
func (b *builder) block(a addr) uint32 {
	if a.sp == spMeta {
		return a.n
	}
	return b.dataBase + a.n
}

// runBlock maps metadata block m through the runs of a metadata file to a
// physical partition block (UDF 2.50 2.2.13).
func runBlock(runs []Run, m uint32) uint32 {
	for _, r := range runs {
		if m < r.Blocks {
			return r.Start + m
		}
		m -= r.Blocks
	}
	panic("udftest: metadata block beyond the Metadata File")
}

func (b *builder) sector(a addr) uint64 {
	if a.sp == spMeta {
		return partitionStart + uint64(runBlock(b.metaRuns, a.n))
	}
	return partitionStart + uint64(b.dataBase) + uint64(a.n)
}

// put records one block; a block of the metadata partition is also written
// to the mirror when the mirror has its own allocation.
func (b *builder) put(a addr, blk []byte) {
	b.im.SetSector(b.sector(a), blk)
	if a.sp == spMeta && b.dup {
		b.im.SetSector(partitionStart+uint64(runBlock(b.mirrorRuns, a.n)), blk)
	}
}

func (b *builder) encode(sets []FileSet) *Layout {
	b.im = NewImage(b.last + 1)
	lay := &Layout{
		PartitionStart: partitionStart, PartitionLength: b.partLen,
		MetadataFile: b.metaFE, MirrorFile: b.mirrorFE, MetadataBlocks: b.metaLen,
		MetadataRuns: b.metaRuns, MirrorRuns: b.mirrorRuns,
		FSDBlock: b.block(b.fsds[0]), DataBlockStart: b.dataBase,
		Entries: map[string]EntryLoc{}, LVID: lvidStart,
		Anchors: b.anchors, Files: b.files, Dirs: b.dirs,
	}
	if b.meta {
		lay.MetadataExtentStart = b.metaRuns[0].Start
		lay.MirrorExtentStart = b.mirrorRuns[0].Start
	}
	lay.PartitionSector = func(ref uint16, block uint32) uint64 {
		if ref == 1 && b.meta {
			return partitionStart + uint64(runBlock(b.metaRuns, block))
		}
		return partitionStart + uint64(block)
	}

	b.encodeVRS()
	lay.MainVDS = b.encodeVDS(mainVDSStart)
	if b.reserveAt != 0 {
		lay.ReserveVDS = b.encodeVDS(b.reserveAt)
	}
	b.encodeLVID()
	for _, n := range lay.Anchors {
		b.encodeAVDP(n)
	}
	if b.meta {
		b.encodeMetadataFile(b.metaFE, 250, b.metaRuns)
		b.encodeMetadataFile(b.mirrorFE, 251, b.mirrorRuns)
	}
	for i := range sets {
		b.encodeFSD(b.fsds[i], &sets[i], b.roots[i])
	}
	td := make([]byte, SectorSize)
	Tag(TagTD, b.ver, b.block(b.fsdTD), td, 512-tagSize)
	b.put(b.fsdTD, td)
	for _, r := range b.roots {
		b.encodeTree(r, lay)
	}
	return lay
}

func (b *builder) encodeVRS() {
	n := uint64(vrsStart)
	vsd := func(typ uint8, id string) {
		s := make([]byte, SectorSize)
		s[0] = typ
		copy(s[1:6], id)
		s[6] = 1
		b.im.SetSector(n, s)
		n++
	}
	if b.s.Bridge {
		// ECMA-119 descriptor headers only (Primary Volume Descriptor and
		// Volume Descriptor Set Terminator); ECMA-167 2/8.3.1 allows them
		// before the extended area.
		vsd(1, "CD001")
		vsd(255, "CD001")
	}
	vsd(0, "BEA01")
	if b.s.Revision < 0x0200 {
		vsd(0, "NSR02")
	} else {
		vsd(0, "NSR03")
	}
	vsd(0, "TEA01")
}

func (b *builder) implID() []byte { return EntityID(ImplementationID, nil) }

func (b *builder) nsr() string {
	if b.s.Revision < 0x0200 {
		return "+NSR02"
	}
	return "+NSR03"
}

func (b *builder) maps() []byte {
	m := []byte{1, 6, 1, 0, 0, 0} // Type 1 map (3/10.7.2): volume 1, partition 0
	if b.meta {
		md := make([]byte, 64) // UDF 2.50 2.2.10
		md[0], md[1] = 2, 64
		copy(md[4:], EntityID("*UDF Metadata Partition", UDFSuffix(b.s.Revision)))
		le.PutUint16(md[36:], 1)
		le.PutUint16(md[38:], 0)
		le.PutUint32(md[40:], b.metaFE)
		le.PutUint32(md[44:], b.mirrorFE)
		le.PutUint32(md[48:], 0xFFFFFFFF)
		le.PutUint32(md[52:], metadataUnit)
		le.PutUint16(md[56:], metadataUnit)
		if b.dup {
			md[58] = 1
		}
		m = append(m, md...)
	}
	for _, r := range b.s.ExtraMaps {
		m = append(m, r.Type, byte(2+len(r.Body)))
		m = append(m, r.Body...)
	}
	return m
}

func (b *builder) numMaps() int {
	n := 1 + len(b.s.ExtraMaps)
	if b.meta {
		n++
	}
	return n
}

func (b *builder) encodeVDS(at uint64) VDS {
	v := VDS{PVD: at, IUVD: at + 1, PD: at + 2, LVD: at + 3, USD: at + 4, TD: at + 5}
	rec := Timestamp(DefaultTime, 0)

	pvd := make([]byte, SectorSize) // ECMA-167 3/10.1; UDF 2.50 2.2.2
	le.PutUint32(pvd[16:], 1)
	le.PutUint32(pvd[20:], 0)
	copy(pvd[24:], DString(VolumeID, 32, 8))
	le.PutUint16(pvd[56:], 1)
	le.PutUint16(pvd[58:], 1)
	le.PutUint16(pvd[60:], 2)
	le.PutUint16(pvd[62:], 3)
	le.PutUint32(pvd[64:], 1)
	le.PutUint32(pvd[68:], 1)
	copy(pvd[72:], DString(VolumeSetID, 128, 8))
	copy(pvd[200:], charspecCS0())
	copy(pvd[264:], charspecCS0())
	copy(pvd[344:], EntityID(ImplementationID, nil))
	copy(pvd[376:], rec[:])
	copy(pvd[388:], b.implID())
	Tag(TagPVD, b.ver, uint32(v.PVD), pvd, 512-tagSize)
	b.im.SetSector(v.PVD, pvd)

	iuvd := make([]byte, SectorSize) // ECMA-167 3/10.4; UDF 2.50 2.2.7
	le.PutUint32(iuvd[16:], 2)
	copy(iuvd[20:], EntityID("*UDF LV Info", UDFSuffix(b.s.Revision)))
	copy(iuvd[52:], charspecCS0())
	copy(iuvd[116:], DString(LogicalVolumeID, 128, 8))
	copy(iuvd[352:], b.implID())
	Tag(TagIUVD, b.ver, uint32(v.IUVD), iuvd, 512-tagSize)
	b.im.SetSector(v.IUVD, iuvd)

	pd := make([]byte, SectorSize) // ECMA-167 3/10.5; UDF 2.50 2.2.14
	le.PutUint32(pd[16:], 3)
	le.PutUint16(pd[20:], 1)
	le.PutUint16(pd[22:], 0)
	copy(pd[24:], EntityID(b.nsr(), nil))
	le.PutUint32(pd[184:], 1)
	le.PutUint32(pd[188:], partitionStart)
	le.PutUint32(pd[192:], b.partLen)
	copy(pd[196:], b.implID())
	Tag(TagPD, b.ver, uint32(v.PD), pd, 512-tagSize)
	b.im.SetSector(v.PD, pd)

	maps := b.maps()
	lvd := make([]byte, SectorSize) // ECMA-167 3/10.6; UDF 2.50 2.2.4
	le.PutUint32(lvd[16:], 4)
	copy(lvd[20:], charspecCS0())
	copy(lvd[84:], DString(LogicalVolumeID, 128, 8))
	le.PutUint32(lvd[212:], SectorSize)
	copy(lvd[216:], EntityID("*OSTA UDF Compliant", DomainSuffix(b.s.Revision, 0)))
	copy(lvd[248:], LongAD(uint32(len(b.fsds)+1)*SectorSize, 0, b.block(b.fsds[0]), b.ref(b.fsds[0])))
	le.PutUint32(lvd[264:], uint32(len(maps)))
	le.PutUint32(lvd[268:], uint32(b.numMaps()))
	copy(lvd[272:], b.implID())
	copy(lvd[432:], extentAD(lvidSectors*SectorSize, lvidStart))
	copy(lvd[440:], maps)
	Tag(TagLVD, b.ver, uint32(v.LVD), lvd, 440+len(maps)-tagSize)
	b.im.SetSector(v.LVD, lvd)

	usd := make([]byte, SectorSize) // ECMA-167 3/10.8, no extents
	le.PutUint32(usd[16:], 5)
	Tag(TagUSD, b.ver, uint32(v.USD), usd, 24-tagSize)
	b.im.SetSector(v.USD, usd)

	td := make([]byte, SectorSize) // ECMA-167 3/10.9
	Tag(TagTD, b.ver, uint32(v.TD), td, 512-tagSize)
	b.im.SetSector(v.TD, td)
	return v
}

func (b *builder) encodeLVID() {
	lvid := make([]byte, SectorSize) // ECMA-167 3/10.10; UDF 2.50 2.2.6
	rec := Timestamp(DefaultTime, 0)
	copy(lvid[16:], rec[:])
	le.PutUint32(lvid[28:], 1) // Close Integrity Descriptor
	// Logical Volume Contents Use: Logical Volume Header Descriptor
	// (ECMA-167 4/14.15; UDF 2.50 3.2.1), the next Unique ID.
	le.PutUint64(lvid[40:], b.nextUID)
	np := b.numMaps()
	le.PutUint32(lvid[72:], uint32(np))
	le.PutUint32(lvid[76:], 46)
	// Free Space Table and Size Table (UDF 2.50 2.2.6.2, 2.2.6.3): true
	// counts for the physical and metadata partitions, #FFFFFFFF (not
	// known, as for virtual partitions) for raw extra maps.
	free, sizes := lvid[80:], lvid[80+4*np:]
	used := b.dataNext
	if b.meta {
		used = 1 + b.metaRec + b.dataNext + 1
		if b.dup {
			used += b.metaRec
		}
	}
	le.PutUint32(free[0:], b.partLen-used)
	le.PutUint32(sizes[0:], b.partLen)
	i := 1
	if b.meta {
		le.PutUint32(free[4:], b.metaLen-b.metaNext)
		le.PutUint32(sizes[4:], b.metaLen)
		i++
	}
	for ; i < np; i++ {
		le.PutUint32(free[4*i:], 0xFFFFFFFF)
		le.PutUint32(sizes[4*i:], 0xFFFFFFFF)
	}
	iu := lvid[80+8*np:] // UDF 2.50 2.2.6.4
	copy(iu[0:], b.implID())
	le.PutUint32(iu[32:], b.files)
	le.PutUint32(iu[36:], b.dirs)
	le.PutUint16(iu[40:], b.s.Revision)
	le.PutUint16(iu[42:], b.s.Revision)
	le.PutUint16(iu[44:], b.s.Revision)
	Tag(TagLVID, b.ver, lvidStart, lvid, 80+8*np+46-tagSize)
	b.im.SetSector(lvidStart, lvid)
	td := make([]byte, SectorSize)
	Tag(TagTD, b.ver, lvidStart+1, td, 512-tagSize)
	b.im.SetSector(lvidStart+1, td)
}

func (b *builder) encodeAVDP(n uint64) {
	a := make([]byte, SectorSize) // ECMA-167 3/10.2; UDF 2.50 2.2.3
	copy(a[16:], extentAD(vdsSectors*SectorSize, mainVDSStart))
	if b.reserveAt == 0 {
		copy(a[24:], extentAD(vdsSectors*SectorSize, mainVDSStart))
	} else {
		copy(a[24:], extentAD(vdsSectors*SectorSize, uint32(b.reserveAt)))
	}
	Tag(TagAVDP, b.ver, uint32(n), a, 512-tagSize)
	b.im.SetSector(n, a)
}

// entryParams are the fields of a File Entry or Extended File Entry.
type entryParams struct {
	ext                  bool
	fileType             uint8
	strategy             uint16
	prior                uint32
	parent               []byte // lb_addr, 6 bytes
	flags                uint16
	uid, gid, perms      uint32
	links                uint16
	size, recordedBlocks uint64
	mtime                time.Time
	tz                   int
	uniqueID             uint64
	ad                   []byte
}

// entry encodes a File Entry (ECMA-167 4/14.9) or an Extended File Entry
// (4/14.17) with no extended attributes; the tag is left to the caller.
func (b *builder) entry(p entryParams) []byte {
	e := make([]byte, SectorSize)
	icbTag(e[16:36], p.prior, p.strategy, p.fileType, p.parent, p.flags)
	le.PutUint32(e[36:], p.uid)
	le.PutUint32(e[40:], p.gid)
	le.PutUint32(e[44:], p.perms)
	le.PutUint16(e[48:], p.links)
	le.PutUint64(e[56:], p.size)
	ts := Timestamp(p.mtime, p.tz)
	if p.ext {
		le.PutUint64(e[64:], p.size)
		le.PutUint64(e[72:], p.recordedBlocks)
		for _, off := range []int{80, 92, 104, 116} {
			copy(e[off:], ts[:])
		}
		le.PutUint32(e[128:], 1)
		copy(e[168:], b.implID())
		le.PutUint64(e[200:], p.uniqueID)
		le.PutUint32(e[212:], uint32(len(p.ad)))
		copy(e[216:], p.ad)
		return e[:216+len(p.ad)]
	}
	le.PutUint64(e[64:], p.recordedBlocks)
	for _, off := range []int{72, 84, 96} {
		copy(e[off:], ts[:])
	}
	le.PutUint32(e[108:], 1)
	copy(e[128:], b.implID())
	le.PutUint64(e[160:], p.uniqueID)
	le.PutUint32(e[172:], uint32(len(p.ad)))
	copy(e[176:], p.ad)
	return e[:176+len(p.ad)]
}

// icbTag encodes an icbtag (ECMA-167 4/14.6) into b (20 bytes). Strategy
// 4096 records Strategy Parameter 1 and Maximum Number of Entries 2 (UDF
// 2.50 6.6); strategy 4 records 1 entry.
func icbTag(b []byte, prior uint32, strategy uint16, fileType uint8, parent []byte, flags uint16) {
	le.PutUint32(b[0:], prior)
	le.PutUint16(b[4:], strategy)
	if strategy == 4096 {
		le.PutUint16(b[6:], 1)
		le.PutUint16(b[8:], 2)
	} else {
		le.PutUint16(b[8:], 1)
	}
	b[11] = fileType
	copy(b[12:18], parent)
	le.PutUint16(b[18:], flags)
}

func lbAddr(block uint32, ref uint16) []byte {
	b := make([]byte, 6)
	le.PutUint32(b[0:], block)
	le.PutUint16(b[4:], ref)
	return b
}

// tagEntry tags an encoded entry and pads it to a block.
func (b *builder) tagEntry(e []byte, ext bool, loc uint32) []byte {
	id := TagFE
	if ext {
		id = TagEFE
	}
	Tag(id, b.ver, loc, e, len(e)-tagSize)
	blk := make([]byte, SectorSize)
	copy(blk, e)
	return blk
}

func (b *builder) encodeMetadataFile(at uint32, fileType uint8, runs []Run) {
	var ad []byte
	for _, r := range runs {
		ad = append(ad, ShortAD(r.Blocks*SectorSize, 0, r.Start)...)
	}
	if na := b.metaLen - b.metaRec; na > 0 {
		ad = append(ad, ShortAD(na*SectorSize, 2, 0)...)
	}
	e := b.entry(entryParams{
		ext: true, fileType: fileType, strategy: 4, parent: make([]byte, 6), flags: FormShort,
		size: uint64(b.metaLen) * SectorSize, recordedBlocks: uint64(b.metaRec),
		mtime: DefaultTime, ad: ad,
	})
	b.im.SetSector(partitionStart+uint64(at), b.tagEntry(e, true, at))
}

func (b *builder) encodeFSD(at addr, fs *FileSet, root *pnode) {
	d := make([]byte, SectorSize) // ECMA-167 4/14.1; UDF 2.50 2.3.2
	rec := Timestamp(DefaultTime, 0)
	copy(d[16:], rec[:])
	le.PutUint16(d[28:], 3)
	le.PutUint16(d[30:], 3)
	le.PutUint32(d[32:], 1)
	le.PutUint32(d[36:], 1)
	le.PutUint32(d[40:], fs.Number)
	le.PutUint32(d[44:], fs.DescNumber)
	copy(d[48:], charspecCS0())
	copy(d[112:], DString(LogicalVolumeID, 128, 8))
	copy(d[240:], charspecCS0())
	copy(d[304:], DString(FileSetID, 32, 8))
	copy(d[400:], LongAD(root.icbLen, 0, b.block(root.icb), b.ref(root.icb)))
	copy(d[416:], EntityID("*OSTA UDF Compliant", DomainSuffix(b.s.Revision, 0)))
	Tag(TagFSD, b.ver, b.block(at), d, 512-tagSize)
	b.put(at, d)
}

func (b *builder) encodeTree(n *pnode, lay *Layout) {
	switch n.kind {
	case kDir:
		b.encodeDir(n, lay)
		for _, k := range n.kids {
			b.encodeTree(k, lay)
		}
	case kFile:
		if !n.deleted {
			b.encodeFile(n, lay)
		}
	case kLink:
		b.encodeLink(n, lay)
	}
}

func (b *builder) loc(n *pnode) EntryLoc {
	return EntryLoc{Partition: b.ref(n.icb), Block: b.block(n.icb), Sector: b.sector(n.icb)}
}

// icbAD is the long_ad of a FID naming n (ECMA-167 4/14.4.5) with the UDF
// Unique ID in its Implementation Use (UDF 2.50 2.3.4.3).
func (b *builder) icbAD(n *pnode) []byte {
	if n.deleted {
		return make([]byte, 16)
	}
	ad := LongAD(n.icbLen, 0, b.block(n.icb), b.ref(n.icb))
	le.PutUint32(ad[12:], uint32(n.uniqueID))
	return ad
}

// fid encodes a File Identifier Descriptor (ECMA-167 4/14.4) with tag
// location loc.
func (b *builder) fid(loc uint32, chars uint8, icb, name []byte, liu int) []byte {
	size := pad4(38 + liu + len(name))
	f := make([]byte, size)
	le.PutUint16(f[16:], 1)
	f[18] = chars
	f[19] = byte(len(name))
	copy(f[20:], icb)
	le.PutUint16(f[36:], uint16(liu))
	if liu >= 32 {
		copy(f[38:], b.implID())
	}
	copy(f[38+liu:], name)
	Tag(TagFID, b.ver, loc, f, size-tagSize)
	return f
}

func (b *builder) encodeDir(n *pnode, lay *Layout) {
	// Directory data: the parent FID (4/14.4.3 Parent bit), then the
	// children. A FID's tag location is the block holding its first byte
	// (the ICB's block when embedded).
	data := make([]byte, 0, n.dataLen)
	fidLoc := func() uint32 {
		if n.form == FormEmbedded {
			return b.block(n.icb)
		}
		o := int64(len(data))
		return b.block(n.dataAt[o/n.chunk]) + uint32(o%n.chunk/SectorSize)
	}
	data = append(data, b.fid(fidLoc(), 0x0A, b.icbAD(n.parent), nil, n.lius[0])...)
	links := uint16(1)
	for i, k := range n.kids {
		data = append(data, b.fid(fidLoc(), k.chars, b.icbAD(k), k.name, n.lius[i+1])...)
		if k.kind == kDir {
			links++
		}
	}
	loc := b.loc(n)
	var ad []byte
	var recorded uint64
	if n.form == FormEmbedded {
		ad = data
	} else {
		for i, at := range n.dataAt {
			part := data[int64(i)*n.chunk : min(int64(i+1)*n.chunk, int64(len(data)))]
			ad = append(ad, ShortAD(uint32(len(part)), 0, b.block(at))...)
			recorded += uint64(blocks(int64(len(part))))
			for j := range blocks(int64(len(part))) {
				b.put(addr{at.sp, at.n + j}, part[int(j)*SectorSize:min(int(j+1)*SectorSize, len(part))])
			}
			loc.DataSectors = append(loc.DataSectors, b.sector(at))
		}
	}
	e := b.entry(entryParams{
		ext: n.ext, fileType: 4, strategy: 4, parent: make([]byte, 6), flags: uint16(n.form),
		perms: 0x14A5, links: links, size: uint64(len(data)), recordedBlocks: recorded,
		mtime: DefaultTime, uniqueID: n.uniqueID, ad: ad,
	})
	b.put(n.icb, b.tagEntry(e, n.ext, b.block(n.icb)))
	lay.Entries[n.path] = loc
}

func (b *builder) encodeLink(n *pnode, lay *Layout) {
	e := b.entry(entryParams{
		fileType: 12, strategy: 4, parent: make([]byte, 6), flags: FormEmbedded,
		perms: 0x14A5, links: 1, size: uint64(n.dataLen), mtime: DefaultTime,
		uniqueID: n.uniqueID, ad: n.data,
	})
	b.put(n.icb, b.tagEntry(e, false, b.block(n.icb)))
	lay.Entries[n.path] = b.loc(n)
}

// ad encodes one allocation descriptor of the file's form.
func (b *builder) ad(form int, length uint32, typ uint8, at addr, allocated bool) []byte {
	var block uint32
	var ref uint16
	if allocated {
		block, ref = b.block(at), b.ref(at)
	}
	switch form {
	case FormLong:
		return LongAD(length, typ, block, ref)
	case FormExt:
		rec := uint32(0)
		if typ == 0 || typ == 3 {
			rec = length
		}
		return ExtAD(length, rec, length, typ, block, ref)
	default:
		return ShortAD(length, typ, block)
	}
}

func (b *builder) encodeFile(n *pnode, lay *Layout) {
	f := n.file
	loc := b.loc(n)
	size := f.size()

	// Data.
	var recorded uint64
	var ads [][]byte
	for _, x := range n.exts {
		if x.typ == 2 {
			loc.DataSectors = append(loc.DataSectors, 0)
			ads = append(ads, b.ad(n.form, uint32(x.length), 2, addr{}, false))
			continue
		}
		if x.typ == 0 {
			recorded += uint64(blocks(x.length))
		}
		s := b.sector(x.at)
		loc.DataSectors = append(loc.DataSectors, s)
		ads = append(ads, b.ad(n.form, uint32(x.length), x.typ, x.at, true))
		if x.typ == 0 {
			b.writeData(f, s, x.off, x.length)
		}
	}

	// Descriptors in the entry, then in the AEDs (UDF 2.50 2.3.11).
	var entryAD []byte
	switch {
	case n.form == FormEmbedded:
		entryAD = n.data
	case len(n.aeds) == 0:
		for _, a := range ads {
			entryAD = append(entryAD, a...)
		}
	default:
		k := n.perAED
		chunk := func(i int) []byte {
			var out []byte
			for _, a := range ads[min(i*k, len(ads)):min((i+1)*k, len(ads))] {
				out = append(out, a...)
			}
			if i < len(n.aeds) {
				out = append(out, b.ad(n.form, SectorSize, 3, n.aeds[i], true)...)
			}
			return out
		}
		entryAD = chunk(0)
		for i, at := range n.aeds {
			body := chunk(i + 1)
			blk := make([]byte, SectorSize)
			le.PutUint32(blk[20:], uint32(len(body)))
			copy(blk[24:], body)
			Tag(TagAED, b.ver, b.block(at), blk, 8+len(body))
			b.put(at, blk)
			loc.AEDSectors = append(loc.AEDSectors, b.sector(at))
		}
	}

	fileType := f.FileType
	if fileType == 0 {
		fileType = 5
	}
	perms := f.Permissions
	if perms == 0 {
		perms = 0x1084
	}
	mtime := f.ModTime
	if mtime.IsZero() {
		mtime = DefaultTime
	}
	p := entryParams{
		ext: n.ext, fileType: fileType, strategy: 4, parent: make([]byte, 6), flags: uint16(n.form),
		uid: f.UID, gid: f.GID, perms: perms, links: 1, size: uint64(size), recordedBlocks: recorded,
		mtime: mtime, tz: f.TZ, uniqueID: n.uniqueID, ad: entryAD,
	}
	if len(n.chain) == 0 {
		b.put(n.icb, b.tagEntry(b.entry(p), n.ext, b.block(n.icb)))
		lay.Entries[n.path] = loc
		return
	}
	// Strategy 4096 (UDF 2.50 6.6): each ICB holds a direct entry and an
	// Indirect Entry to the next ICB; the last one a Terminal Entry.
	p.strategy = 4096
	for i, at := range n.chain {
		q := p
		q.prior = uint32(i)
		if i > 0 {
			q.parent = lbAddr(b.block(n.chain[i-1]), b.ref(at))
		}
		if i < len(n.chain)-1 {
			q.size, q.recordedBlocks, q.ad = 0, 0, nil
		}
		b.put(at, b.tagEntry(b.entry(q), n.ext, b.block(at)))
		next := addr{at.sp, at.n + 1}
		ie := make([]byte, SectorSize)
		// Parent ICB Location (4/14.6.7): the ICB whose Indirect Entry
		// names this ICB, that is the previous one; none for the first.
		parent := make([]byte, 6)
		if i > 0 {
			parent = lbAddr(b.block(n.chain[i-1]), b.ref(at))
		}
		if i < len(n.chain)-1 {
			icbTag(ie[16:36], 0, 4096, 3, parent, 0) // 4/14.7
			copy(ie[36:], LongAD(2*SectorSize, 0, b.block(n.chain[i+1]), b.ref(at)))
			Tag(TagIE, b.ver, b.block(next), ie, 52-tagSize)
		} else {
			icbTag(ie[16:36], 0, 4096, 11, parent, 0) // 4/14.8
			Tag(TagTE, b.ver, b.block(next), ie, 36-tagSize)
		}
		b.put(next, ie)
		loc.Chain = append(loc.Chain, b.sector(at))
	}
	lay.Entries[n.path] = loc
}

// writeData records length bytes of the file from offset off at sector s:
// stored sectors for Data, computed sectors for Pattern.
func (b *builder) writeData(f *File, s uint64, off, length int64) {
	count := uint64(blocks(length))
	if f.Data != nil {
		for i := range count {
			from := off + int64(i)*SectorSize
			b.im.SetSector(s+i, f.Data[from:min(from+SectorSize, off+length)])
		}
		return
	}
	if f.Pattern == nil && f.Fill == nil {
		return
	}
	end := off + length
	b.im.addLazy(s, count, func(sector uint64, buf []byte) {
		from := off + int64(sector-s)*SectorSize
		f.read(from, buf[:min(SectorSize, end-from)])
	})
}
