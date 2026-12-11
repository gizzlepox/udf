package udf

import (
	"encoding/binary"
	"errors"
	"math"
	"strconv"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// ICB strategy types read (ECMA-167 4/14.6.2; UDF 2.50 2.3.5.1).
const (
	strategy4    = 4    // a single direct entry (ECMA-167 4/A.5)
	strategy4096 = 4096 // a linked list of direct entries (UDF 2.50 6.6)
)

// icbTransformed is ICB Tag Flags bit 11, Transformed (ECMA-167 4/14.6.8).
const icbTransformed = 1 << 11

// File types (ECMA-167 4/14.6.6; UDF 2.50 2.3.5.2) besides those of the
// Metadata File and its mirror (partition.go).
const (
	fileTypeUnspecified = 0
	fileTypeDirectory   = 4
	fileTypeRegular     = 5
	fileTypeBlockDevice = 6
	fileTypeCharDevice  = 7
	fileTypeFIFO        = 9
	fileTypeSocket      = 10
	fileTypeSymlink     = 12
	fileTypeVAT         = 248
	fileTypeRealTime    = 249
	fileTypeBitmap      = 252
)

// entry is a file as its ICB describes it: the prevailing File Entry or
// Extended File Entry (ECMA-167 4/14.9, 4/14.17; UDF 2.50 2.3.6) with its
// data space resolved (4/8.8.2, 4/12).
type entry struct {
	addr     desc.LBAddr // ICB address (after strategy 4096 resolution: of the prevailing entry)
	ref      uint16      // partition of the ICB (short_ad target)
	raw      desc.Entry  // decoded entry without the AD bytes retained
	fileType uint8
	size     int64
	embedded []byte   // form 3
	ext      []extent // forms 0..2: sorted, contiguous from 0, covering >= size
}

// errNoTag marks a block after a strategy 4096 direct entry that holds no
// descriptor tag: the chain ends there (UDF 2.50 6.6, design 6.6).
var errNoTag = errors.New("udf: no descriptor tag")

// readEntry resolves the ICB at addr (strategy 4 or 4096), decodes the
// entry, follows AEDs and builds the extent map (design 6.6). Only the
// Extent Location of addr is used (ECMA-167 4/14.4.5); its partition is
// the partition of the ICB.
//
// Strategy 4 (ECMA-167 4/A.5): the ICB is the entry. Strategy 4096 (UDF
// 2.50 6.6): see resolveICB. Other strategies are an *UnsupportedError.
// The entry is a File Entry or an Extended File Entry with its Tag
// Location the ICB block (4/7.2.8); its File Type must be one a directory
// may reference (design 6.6, ECMA-167 4/14.6.6, UDF 2.50 2.3.5.2); ICB
// Flags bit 11 (Transformed, 4/14.6.8) is an *UnsupportedError; the
// Information Length (4/14.9.10) must fit an int64. The allocation
// descriptor form is Flags bits 0 to 2 (4/14.6.8): embedded data must be
// exactly Information Length bytes; forms 4 to 7 are a *CorruptError;
// short_ad, long_ad and ext_ad build the extent map (see extents).
func (s *space) readEntry(addr desc.LongAD) (*entry, error) {
	raw, at, err := s.resolveICB(addr.Location)
	if err != nil {
		return nil, err
	}
	off := s.blockOffset(at)
	name := desc.DescriptorName(raw.Tag.ID)
	bad := func(section, reason string) error {
		return &udferr.CorruptError{Structure: name, Section: section, Offset: off, Reason: reason}
	}
	if err := checkFileType(raw.ICB.FileType, bad); err != nil {
		return nil, err
	}
	if raw.ICB.Flags&icbTransformed != 0 {
		return nil, &UnsupportedError{Feature: "transformed file data", Section: "ECMA-167 4/14.6.8"}
	}
	if raw.InfoLength > math.MaxInt64 {
		return nil, bad("ECMA-167 4/14.9.10", "information length "+strconv.FormatUint(raw.InfoLength, 10)+
			" exceeds the largest file offset")
	}
	e := &entry{addr: at, ref: at.Partition, fileType: raw.ICB.FileType, size: int64(raw.InfoLength)}
	switch form := raw.ICB.Form(); form {
	case desc.FormEmbedded:
		if uint64(len(raw.AD)) != raw.InfoLength {
			return nil, bad("ECMA-167 4/14.6.8", "embedded data of "+strconv.Itoa(len(raw.AD))+
				" bytes, information length "+strconv.FormatUint(raw.InfoLength, 10))
		}
		e.embedded = raw.AD
	case desc.FormShort, desc.FormLong, desc.FormExt:
		if e.ext, err = s.extents(raw, at, off, e.size); err != nil {
			return nil, err
		}
	default:
		return nil, bad("ECMA-167 4/14.6.8", "allocation descriptor form "+strconv.Itoa(form)+" is reserved")
	}
	raw.AD = nil
	e.raw = raw
	return e, nil
}

// checkFileType accepts the file types a directory may reference (design
// 6.6): 0 and 5 (bytes), 4 (directory), 12 (symbolic link), 6, 7, 9 and 10
// (devices, FIFO, socket) and 249 (real-time file, UDF 2.50 2.3.5.2.1).
// The VAT (248), the Metadata, Mirror and Bitmap Files (250 to 252) are
// never referenced (UDF 2.50 2.3.5.2); any other type (entries of the
// ICB hierarchy, extended attribute and stream files, reserved values,
// ECMA-167 4/14.6.6) is a *CorruptError built by bad.
func checkFileType(typ uint8, bad func(section, reason string) error) error {
	switch typ {
	case fileTypeUnspecified, fileTypeDirectory, fileTypeRegular, fileTypeBlockDevice, fileTypeCharDevice,
		fileTypeFIFO, fileTypeSocket, fileTypeSymlink, fileTypeRealTime:
		return nil
	case fileTypeVAT, fileTypeMetadata, fileTypeMirror, fileTypeBitmap:
		return bad("UDF 2.50 2.3.5.2", "file type "+strconv.Itoa(int(typ))+" is never referenced by a directory")
	default:
		return bad("ECMA-167 4/14.6.6", "file type "+strconv.Itoa(int(typ))+" is not a file a directory may reference")
	}
}

// blockOffset returns the byte offset in the image of logical block at, or
// -1 when it has none.
func (s *space) blockOffset(at desc.LBAddr) int64 {
	n, err := s.sectorOf(at.Partition, at.Block)
	if err != nil {
		return -1
	}
	return offsetOf(n)
}

// readDirect reads the direct entry, a File Entry or an Extended File
// Entry (ECMA-167 4/14.9, 4/14.17), at address at; its Tag Location must
// be the block (4/7.2.8). A block without a descriptor tag fails with a
// *CorruptError that wraps errNoTag.
func (s *space) readDirect(at desc.LBAddr) (desc.Entry, error) {
	var e desc.Entry
	_, err := s.readDescriptor(at.Partition, at.Block, "File Entry", "ECMA-167 4/14.9", func(blk []byte, loc uint32) error {
		if !hasTag(blk) {
			return &udferr.CorruptError{
				Structure: "File Entry", Section: "ECMA-167 4/7.2.1", Offset: -1,
				Reason: "no descriptor tag where the ICB is", Err: errNoTag,
			}
		}
		var err error
		e, err = desc.ParseEntry(blk, loc)
		return err
	})
	return e, err
}

// hasTag reports whether blk starts with a descriptor tag: a valid Tag
// Checksum and a Tag Identifier other than 0, which no descriptor has
// (ECMA-167 4/7.2.1, 4/7.2.3).
func hasTag(blk []byte) bool {
	t, err := desc.ParseTag(blk)
	return err == nil && t.ID != 0
}

// resolveICB returns the prevailing direct entry of the ICB at address at
// and its address. Under strategy 4 (ECMA-167 4/A.5) the entry there is the
// ICB.
// Under strategy 4096 (UDF 2.50 6.6) each ICB holds a direct entry at
// block b and an Indirect Entry at block b+1 (4/14.7) naming the next ICB,
// which is read the same way; a Terminal Entry (4/14.8) or a block without
// a descriptor tag at b+1 ends the list, as does an Indirect Entry whose
// ICB has no descriptor tag where its direct entry belongs (an ICB not yet
// recorded, 4/8.10 Note 12), and the last direct entry read prevails. Any
// other descriptor at b+1 is a *CorruptError. At most 1024
// Indirect Entries are followed (design 9) and an ICB reached twice is a
// loop (*CorruptError). A strategy other than 4 and 4096 is an
// *UnsupportedError (UDF 2.50 2.3.5.1).
func (s *space) resolveICB(at desc.LBAddr) (desc.Entry, desc.LBAddr, error) {
	const section = "UDF 2.50 6.6"
	seen := map[desc.LBAddr]bool{}
	var prev desc.Entry
	var prevAt desc.LBAddr
	for hops := 0; ; hops++ {
		if seen[at] {
			return desc.Entry{}, at, &udferr.CorruptError{
				Structure: "Indirect Entry", Section: section, Offset: s.blockOffset(at),
				Reason: "ICB at block " + strconv.FormatUint(uint64(at.Block), 10) + " of partition " +
					strconv.Itoa(int(at.Partition)) + " is reached twice (loop)",
			}
		}
		seen[at] = true
		e, err := s.readDirect(at)
		if hops > 0 && errors.Is(err, errNoTag) {
			return prev, prevAt, nil
		}
		if err != nil {
			return desc.Entry{}, at, err
		}
		switch e.ICB.Strategy {
		case strategy4:
			return e, at, nil
		case strategy4096:
		default:
			return desc.Entry{}, at, &UnsupportedError{
				Feature: "ICB strategy type", Section: strategySection(e.ICB.Strategy),
			}
		}
		next, ok, err := s.nextICB(at)
		if err != nil || !ok {
			return e, at, err
		}
		if hops == maxStrategy4096Hops {
			return desc.Entry{}, at, &udferr.CorruptError{
				Structure: "Indirect Entry", Section: section, Offset: s.blockOffset(at), Reason: "limit",
			}
		}
		prev, prevAt, at = e, at, next
	}
}

// strategySection is the clause that specifies ICB strategy type st
// (ECMA-167 4/14.6.2, figure 4/16).
func strategySection(st uint16) string {
	if st >= 1 && st <= 3 {
		return "ECMA-167 4/A." + strconv.Itoa(int(st)+1)
	}
	return "ECMA-167 4/14.6.2"
}

// nextICB reads the block after the strategy 4096 direct entry at address at (UDF
// 2.50 6.6) and returns the ICB its Indirect Entry names (ECMA-167
// 4/14.7.3), or ok false when the list ends there: a Terminal Entry
// (4/14.8), a block without a descriptor tag (Tag Checksum failing or Tag
// Identifier 0, 4/7.2.1), the end of the partition (for the metadata
// partition, of the Metadata File, UDF 2.50 2.2.13), or an Indirect ICB
// whose Extent Length is 0 (no ICB specified, 4/14.14.2.2). A tag of
// another descriptor, or an Indirect or Terminal Entry that fails
// verification, is a *CorruptError.
func (s *space) nextICB(at desc.LBAddr) (next desc.LBAddr, ok bool, err error) {
	if at.Block == math.MaxUint32 {
		return next, false, nil
	}
	p, err := s.pmapOf(at.Partition)
	if err != nil {
		return next, false, err
	}
	limit := uint64(p.length)
	if p.kind == pmapMetadata {
		limit = uint64(fileBlocks(s.meta.runs()))
	}
	if uint64(at.Block)+1 >= limit {
		return next, false, nil
	}
	b := at.Block + 1
	var ie *desc.IE
	_, err = s.readDescriptor(at.Partition, b, "Indirect Entry", "ECMA-167 4/14.7", func(blk []byte, loc uint32) error {
		ie = nil
		if !hasTag(blk) {
			return &udferr.CorruptError{
				Structure: "Indirect Entry", Section: "UDF 2.50 6.6", Offset: -1,
				Reason: "no descriptor tag after the direct entry", Err: errNoTag,
			}
		}
		switch id := binary.LittleEndian.Uint16(blk); id {
		case desc.TagIE:
			v, err := desc.ParseIE(blk, loc)
			if err != nil {
				return err
			}
			ie = &v
			return nil
		case desc.TagTE:
			_, err := desc.ParseTE(blk, loc)
			return err
		default:
			return udferr.Corrupt("Indirect Entry", "UDF 2.50 6.6",
				desc.DescriptorName(id)+" after a strategy 4096 direct entry, want an Indirect or Terminal Entry")
		}
	})
	switch {
	case errors.Is(err, errNoTag):
		return next, false, nil
	case err != nil:
		return next, false, err
	case ie == nil || ie.Indirect.Length == 0:
		return next, false, nil
	}
	return ie.Indirect.Location, true, nil
}

// extents builds the extent map of the entry raw recorded at address at (byte
// offset off) whose Information Length is size, from the allocation
// descriptors of its form (ECMA-167 4/12, 4/14.14; UDF 2.50 2.3.10):
//
//   - The sequence ends at the end of the field, at a descriptor of length
//     0, or continues at an Allocation Extent Descriptor named by a
//     descriptor of type 3 (4/12, 4/14.5; UDF 2.50 2.3.11): for a short_ad
//     in the partition of the descriptor (4/14.14.1.2), for a long_ad or
//     ext_ad in the partition it names (4/14.14.2.2). On a volume with a
//     Metadata Partition Map that partition must be the one the type 3
//     descriptor is recorded in (UDF 2.50 2.3.10 NOTE), else a
//     *CorruptError. The AED's tag is
//     verified with its block as Tag Location; its descriptors follow its
//     24 bytes within the block. At most 65536 AEDs and 1048576 descriptors
//     are read, they map to at most 1048576 extents, and an AED reached twice
//     is a loop (design 9).
//   - Every extent contributes its Information Length to the file body
//     (4/14.9.10, 4/12): the Extent Length for a short_ad or long_ad, the
//     Information Length field for an ext_ad (4/14.14.3.3, Note 46). Types
//     1 and 2 read as zeros (4/14.14.1.1, UDF 2.50 5.4); of type 0 the
//     bytes come from the medium and must lie in the partition (3/8.8.1).
//     A short_ad's extent is in the partition of the descriptor
//     (4/14.14.1.2).
//   - Of type 0, an ext_ad whose Information Length differs from its
//     Recorded Length holds transformed data (4/14.14.3.3, Note 46): an
//     *UnsupportedError.
//   - Only the last extent of the File Body may have an Information Length
//     that is not a multiple of the block size; after it only allocated and
//     unrecorded extents of the File Tail may follow (4/12.1, figure 4/8;
//     UDF 2.50 2.3.6.4).
//   - The extents must cover the Information Length of the entry
//     (4/14.9.10); extents wholly past it are dropped, the one holding its
//     last byte is kept whole.
func (s *space) extents(raw desc.Entry, at desc.LBAddr, off, size int64) ([]extent, error) {
	form := raw.ICB.Form()
	name := desc.DescriptorName(raw.Tag.ID)
	b, ref, holder := raw.AD, at.Partition, off // descriptors, their partition, their byte offset
	m := &extentMap{s: s, limit: maxExtents, name: name, off: off}
	count, aeds := 0, 0
	seen := map[desc.LBAddr]bool{}
	for {
		ads, _, err := desc.ParseADs(b, form)
		if err != nil {
			return nil, udferr.WithOffset(err, holder)
		}
		if count += len(ads); count > maxAllocDescriptors {
			return nil, &udferr.CorruptError{Structure: name, Section: "ECMA-167 4/12", Offset: off, Reason: "limit"}
		}
		var cont *desc.AD
		for i := range ads {
			ad := &ads[i]
			if ad.Type == desc.NextExtent {
				cont = ad
				break
			}
			if err := m.add(ad, ref); err != nil {
				return nil, udferr.WithOffset(err, holder)
			}
		}
		if cont == nil {
			break
		}
		aeds++
		if aeds > maxAEDsPerFile {
			return nil, &udferr.CorruptError{
				Structure: "Allocation Extent Descriptor", Section: "ECMA-167 4/14.5", Offset: off, Reason: "limit",
			}
		}
		next := ref
		if cont.HasPartition {
			next = cont.Partition
		}
		if s.meta != nil && next != ref {
			return nil, &udferr.CorruptError{
				Structure: "allocation descriptors", Section: "UDF 2.50 2.3.10", Offset: holder,
				Reason: "continuation extent in partition " + strconv.Itoa(int(next)) +
					", the descriptor is recorded in partition " + strconv.Itoa(int(ref)),
			}
		}
		ref = next
		if seen[desc.LBAddr{Block: cont.Block, Partition: ref}] {
			return nil, &udferr.CorruptError{
				Structure: "Allocation Extent Descriptor", Section: "ECMA-167 4/14.5", Offset: holder,
				Reason: "block " + strconv.FormatUint(uint64(cont.Block), 10) + " is reached twice (loop)",
			}
		}
		seen[desc.LBAddr{Block: cont.Block, Partition: ref}] = true
		var aed desc.AED
		_, err = s.readDescriptor(ref, cont.Block, "Allocation Extent Descriptor", "ECMA-167 4/14.5",
			func(blk []byte, loc uint32) error {
				var err error
				aed, err = desc.ParseAED(blk, loc)
				return err
			})
		if err != nil {
			return nil, err
		}
		b, holder = aed.AD, s.blockOffset(desc.LBAddr{Block: cont.Block, Partition: ref})
	}
	if m.end < size {
		return nil, &udferr.CorruptError{
			Structure: name, Section: "ECMA-167 4/14.9.10", Offset: off,
			Reason: "information length " + strconv.FormatInt(size, 10) + " exceeds the " +
				strconv.FormatInt(m.end, 10) + " bytes the allocation descriptors describe",
		}
	}
	if size == 0 {
		return nil, nil
	}
	return m.ext[:findExtent(m.ext, size-1)+1], nil
}

// extentMap accumulates the extents of a file.
type extentMap struct {
	s       *space
	ext     []extent
	end     int64  // data space described so far
	last    int64  // information length of the last descriptor added
	partial bool   // an extent whose length is not a block multiple was added
	limit   int    // extents allowed (maxExtents)
	name    string // descriptor and byte offset of the entry, for the limit error
	off     int64
}

// add appends the extent of the data descriptor ad (types 0 to 2), recorded
// in partition ref, by the rules of space.extents: it contributes its
// Information Length (ad.Info, equal to the Extent Length for a short_ad
// or long_ad) to the file body.
func (m *extentMap) add(ad *desc.AD, ref uint16) error {
	if m.partial && ad.Type != desc.AllocatedNotRecorded {
		return udferr.Corrupt("allocation descriptors", "ECMA-167 4/12.1",
			"an extent follows one of "+strconv.FormatInt(m.last, 10)+
				" bytes, not a multiple of the block size, that is not the last of the file body")
	}
	off, length := m.end, int64(ad.Info)
	if length%sectorSize != 0 {
		m.partial = true
	}
	m.end += length
	m.last = length
	if ad.Type != desc.Recorded {
		if length > 0 {
			return m.zero(off, length)
		}
		return nil
	}
	if ad.Info != ad.Recorded {
		return &UnsupportedError{Feature: "transformed extent", Section: "ECMA-167 4/14.14.3.3"}
	}
	if length == 0 {
		return nil
	}
	part := ref
	if ad.HasPartition {
		part = ad.Partition
	}
	return m.recorded(part, ad.Block, off, length)
}

// zero appends length bytes that read as zeros from file offset off,
// merged into a preceding zero extent; a new extent counts toward m.limit.
func (m *extentMap) zero(off, length int64) error {
	if k := len(m.ext); k > 0 && m.ext[k-1].pos < 0 {
		m.ext[k-1].length += length
		return nil
	}
	return m.push(extent{off: off, length: length, pos: -1})
}

// push appends e, at most m.limit extents in all (design 9): a descriptor
// in the metadata partition becomes one extent per run of the Metadata File
// it crosses, so the descriptor limit alone does not bound them.
func (m *extentMap) push(e extent) error {
	if len(m.ext) >= m.limit {
		return &udferr.CorruptError{Structure: m.name, Section: "ECMA-167 4/12", Offset: m.off, Reason: "limit"}
	}
	m.ext = append(m.ext, e)
	return nil
}

// recorded appends the length recorded bytes at logical block b of
// partition part from file offset off. In a physical partition the blocks
// must lie inside it (ECMA-167 3/8.8.1). In the metadata partition the
// bytes are metadata blocks, byte b * 2048 of the Metadata File (or the
// Mirror File when the Metadata File entry failed), which must lie inside
// it; they are split at its runs so every pos is physical, and a run not
// allocated reads as zeros (UDF 2.50 2.2.13, design 6.4).
func (m *extentMap) recorded(part uint16, b uint32, off, length int64) error {
	s := m.s
	p, err := s.pmapOf(part)
	if err != nil {
		return err
	}
	if p.kind == pmapPhysical {
		pos, err := s.physicalRange(part, b, length)
		if err != nil {
			return err
		}
		return m.push(extent{off: off, length: length, pos: pos, block: b})
	}
	runs := s.meta.runs()
	blocks := (uint64(length) + sectorSize - 1) / sectorSize
	if total := fileBlocks(runs); uint64(b)+blocks > uint64(total) {
		return udferr.Corrupt("metadata partition", "UDF 2.50 2.2.13",
			strconv.FormatUint(blocks, 10)+" blocks from metadata block "+strconv.FormatUint(uint64(b), 10)+
				" exceed the Metadata File of "+strconv.FormatInt(total, 10)+" blocks")
	}
	start := int64(b) * sectorSize
	for done := int64(0); done < length; {
		r := runs[findRun(runs, start+done)]
		in := start + done - r.fileOff
		k := min(length-done, r.length-in)
		if r.zero {
			if err := m.zero(off+done, k); err != nil {
				return err
			}
		} else if err := m.push(extent{
			off: off + done, length: k, pos: offsetOf(r.sector) + in, block: b + uint32(done/sectorSize), meta: true,
		}); err != nil {
			return err
		}
		done += k
	}
	return nil
}
