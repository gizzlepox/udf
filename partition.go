package udf

import (
	"errors"
	"sort"
	"strconv"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// pmapKind is the kind of partition a partition map describes.
type pmapKind uint8

const (
	pmapPhysical pmapKind = iota // Type 1 Partition Map (ECMA-167 3/10.7.2)
	pmapMetadata                 // Metadata Partition Map (UDF 2.50 2.2.10)
)

// File types of the Metadata File and the Metadata Mirror File (ECMA-167
// 4/14.6.6; UDF 2.50 2.2.13.1).
const (
	fileTypeMetadata = 250
	fileTypeMirror   = 251
)

// Partition Type Identifiers of the UDF Type 2 partition maps that are not
// read (UDF 2.50 2.2.8, 2.2.9).
const (
	virtualPartitionID  = "*UDF Virtual Partition"
	sparablePartitionID = "*UDF Sparable Partition"
)

// pmap is the partition whose partition reference number is its index in
// the partition maps of the Logical Volume Descriptor (ECMA-167 3/8.8,
// 3/10.6.13). start and length are the Partition Starting Location and
// Partition Length of the physical partition (3/10.5.8, 3/10.5.9): the
// partition of a Type 1 map, or for a Metadata Partition Map the partition
// it is recorded on.
type pmap struct {
	kind          pmapKind
	number        uint16 // Partition Number (3/10.7.2.4; UDF 2.50 2.2.10)
	start, length uint32
}

// run is one extent of a mapped file: the length bytes from byte fileOff of
// the file start at sector, or read as zeros when zero (an extent not
// allocated, ECMA-167 4/14.14.1.1).
type run struct {
	fileOff, length int64
	sector          uint64
	zero            bool
}

// metaPartition is the metadata partition of a volume (UDF 2.50 2.2.13):
// partition reference ref, recorded on the physical partition physRef, with
// the runs of the Metadata File (main) and of the Metadata Mirror File
// (mirror; nil when its entry fails verification). duplicate is the
// Duplicate Metadata Flag (2.2.10). mirrorOnly is set when the Metadata
// File entry fails verification and every block is read through the
// mirror (design 6.4).
type metaPartition struct {
	ref, physRef          uint16
	main, mirror          []run
	duplicate, mirrorOnly bool
}

// runs returns the runs metadata blocks are read through: the Metadata File,
// or the Mirror File when mirrorOnly.
func (m *metaPartition) runs() []run {
	if m.mirrorOnly {
		return m.mirror
	}
	return m.main
}

// space is the address space of a logical volume: its partitions by
// partition reference number (ECMA-167 3/8.8, 4/7.1) and the metadata
// partition, if any. blocks caches the descriptor blocks readBlock reads,
// by absolute sector (design 10.3); file data never goes through it.
type space struct {
	vol    *volume
	maps   []pmap
	meta   *metaPartition
	blocks *lru[uint64, []byte]
}

// newSpace resolves the partition maps of the logical volume v (ECMA-167
// 3/10.7). A Type 1 map is a physical partition. A Metadata Partition Map
// (UDF 2.50 2.2.10) must name the partition of a Type 1 map; its Metadata
// File and Metadata Mirror File are loaded by loadMetadataFile (2.2.13.1).
// If the Metadata File entry fails verification the mirror is used for the
// whole volume (mirrorOnly); both failing is a *CorruptError. A second
// Metadata Partition Map is a *CorruptError (2.2.10: a volume with a single
// partition). Virtual (2.2.8), sparable (2.2.9) and other Type 2 maps
// (ECMA-167 3/10.7.3), and maps of type 0 or 3 to 255 (3/10.7.1.1), are an
// *UnsupportedError.
func newSpace(v *volume) (*space, error) {
	s := &space{vol: v, maps: make([]pmap, 0, len(v.lvd.Maps)), blocks: newLRU[uint64, []byte](blockCacheBlocks)}
	var mm *desc.MetadataMap
	for i, m := range v.lvd.Maps {
		switch {
		case m.Type == 1:
			pd, ok := v.pds[m.Number]
			if !ok {
				return nil, lvdError(v, "ECMA-167 3/10.7.2.4", "partition map "+strconv.Itoa(i)+
					" references partition "+strconv.Itoa(int(m.Number))+", which has no Partition Descriptor")
			}
			s.maps = append(s.maps, pmap{kind: pmapPhysical, number: m.Number, start: pd.Start, length: pd.Length})
		case m.Metadata != nil:
			if s.meta != nil {
				return nil, lvdError(v, "UDF 2.50 2.2.10", "partition map "+strconv.Itoa(i)+
					" is a second Metadata Partition Map")
			}
			mm = m.Metadata
			s.meta = &metaPartition{ref: uint16(i), duplicate: mm.Duplicate()}
			s.maps = append(s.maps, pmap{kind: pmapMetadata, number: m.Number})
		case m.Type == 2 && m.TypeID.Is(virtualPartitionID):
			return nil, &UnsupportedError{Feature: "virtual partition", Section: "UDF 2.50 2.2.8"}
		case m.Type == 2 && m.TypeID.Is(sparablePartitionID):
			return nil, &UnsupportedError{Feature: "sparable partition", Section: "UDF 2.50 2.2.9"}
		case m.Type == 2:
			return nil, &UnsupportedError{Feature: "Type 2 partition map", Section: "ECMA-167 3/10.7.3"}
		default:
			return nil, &UnsupportedError{Feature: "partition map type", Section: "ECMA-167 3/10.7.1.1"}
		}
	}
	if s.meta != nil {
		if err := s.loadMeta(mm); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// lvdError is a *CorruptError about the partition maps of the Logical Volume
// Descriptor of v.
func lvdError(v *volume, section, reason string) error {
	return &udferr.CorruptError{
		Structure: "Logical Volume Descriptor", Section: section,
		Offset: offsetOf(uint64(v.lvd.Tag.Location)), Reason: reason,
	}
}

// loadMeta finds the physical partition of the metadata partition and
// loads the Metadata File and the Metadata Mirror File whose entries mm
// locates (UDF 2.50 2.2.10, 2.2.13, design 6.4).
func (s *space) loadMeta(mm *desc.MetadataMap) error {
	m := s.meta
	number := s.maps[m.ref].number
	found := false
	for i, p := range s.maps {
		if p.kind == pmapPhysical && p.number == number {
			m.physRef, found = uint16(i), true
			break
		}
	}
	if !found {
		return lvdError(s.vol, "UDF 2.50 2.2.10", "the Metadata Partition Map names partition "+
			strconv.Itoa(int(number))+", which no Type 1 Partition Map names")
	}
	phys := s.maps[m.physRef]
	s.maps[m.ref].start, s.maps[m.ref].length = phys.start, phys.length

	main, err := loadMetadataFile(s.vol, phys, mm.File, fileTypeMetadata)
	if err != nil && !isCorrupt(err) {
		return err
	}
	mirror, merr := loadMetadataFile(s.vol, phys, mm.Mirror, fileTypeMirror)
	if merr != nil && !isCorrupt(merr) {
		return merr
	}
	switch {
	case err == nil:
		m.main = main
		if merr == nil {
			m.mirror = mirror
		}
	case merr == nil:
		m.mirror, m.mirrorOnly = mirror, true
	default:
		return &udferr.CorruptError{
			Structure: "Metadata File", Section: "UDF 2.50 2.2.13",
			Offset: offsetOf(uint64(phys.start) + uint64(mm.File)),
			Reason: "the Metadata File and the Metadata Mirror File entries fail verification",
			Err:    errors.Join(err, merr),
		}
	}
	return nil
}

// loadMetadataFile reads the File Entry or Extended File Entry of the
// Metadata File (fileType 250) or the Metadata Mirror File (251) at logical
// block loc of the physical partition phys, and returns the runs of its
// data (UDF 2.50 2.2.13.1). The entry must verify with Tag Location loc
// (ECMA-167 4/7.2.8) and carry the file type; its allocation descriptors
// must be short_ads, each of type 0 (recorded, inside phys) or 2 (not
// allocated, read as zeros), never 3: the file has no Allocation Extent
// Descriptors. Each extent must be a whole number of blocks (a multiple of
// the Allocation Unit Size, 2.2.13.1), and the Information Length must
// equal their sum. A File Entry is accepted like an Extended File Entry
// (design 3.3 quirk 2). Any failure is a *CorruptError at the entry.
func loadMetadataFile(v *volume, phys pmap, loc uint32, fileType uint8) ([]run, error) {
	name := "Metadata File"
	if fileType == fileTypeMirror {
		name = "Metadata Mirror File"
	}
	const section = "UDF 2.50 2.2.13.1"
	n := uint64(phys.start) + uint64(loc)
	off := offsetOf(n)
	bad := func(reason string) error {
		return &udferr.CorruptError{Structure: name, Section: section, Offset: off, Reason: reason}
	}
	if loc >= phys.length {
		return nil, &udferr.CorruptError{
			Structure: name, Section: "ECMA-167 3/8.8.1", Offset: -1,
			Reason: "entry at block " + strconv.FormatUint(uint64(loc), 10) +
				" is beyond the partition of " + strconv.FormatUint(uint64(phys.length), 10) + " blocks",
		}
	}
	blk, err := v.rd.readSectors(n, 1, name, section)
	if err != nil {
		return nil, err
	}
	e, err := desc.ParseEntry(blk, loc)
	if err != nil {
		return nil, udferr.WithOffset(err, off)
	}
	if e.ICB.FileType != fileType {
		return nil, bad("file type " + strconv.Itoa(int(e.ICB.FileType)) + ", want " + strconv.Itoa(int(fileType)))
	}
	if form := e.ICB.Form(); form != desc.FormShort {
		return nil, bad("allocation descriptor form " + strconv.Itoa(form) + ", want short_ad")
	}
	ads, _, err := desc.ParseADs(e.AD, desc.FormShort)
	if err != nil {
		return nil, udferr.WithOffset(err, off)
	}
	runs := make([]run, 0, len(ads))
	var size int64
	for i, ad := range ads {
		at := "allocation descriptor " + strconv.Itoa(i)
		switch ad.Type {
		case desc.Recorded, desc.NotAllocated:
		case desc.NextExtent:
			return nil, bad(at + " has type 3: the file has no Allocation Extent Descriptors")
		default:
			return nil, bad(at + " has type " + strconv.Itoa(int(ad.Type)) + ", want 0 or 2")
		}
		if ad.Length%sectorSize != 0 {
			return nil, bad(at + " has length " + strconv.FormatUint(uint64(ad.Length), 10) +
				", not a whole number of blocks")
		}
		r := run{fileOff: size, length: int64(ad.Length), zero: ad.Type == desc.NotAllocated}
		if !r.zero {
			blocks := uint64(ad.Length) / sectorSize
			if uint64(ad.Block)+blocks > uint64(phys.length) {
				return nil, &udferr.CorruptError{
					Structure: name, Section: "ECMA-167 3/8.8.1", Offset: off,
					Reason: at + " covers blocks " + strconv.FormatUint(uint64(ad.Block), 10) + " to " +
						strconv.FormatUint(uint64(ad.Block)+blocks-1, 10) + " of a partition of " +
						strconv.FormatUint(uint64(phys.length), 10) + " blocks",
				}
			}
			r.sector = uint64(phys.start) + uint64(ad.Block)
		}
		runs = append(runs, r)
		size += r.length
	}
	if uint64(size) != e.InfoLength {
		return nil, bad("information length " + strconv.FormatUint(e.InfoLength, 10) +
			", the allocation descriptors describe " + strconv.FormatInt(size, 10) + " bytes")
	}
	return runs, nil
}

// pmapOf returns the partition with reference number ref (ECMA-167 3/8.8).
func (s *space) pmapOf(ref uint16) (pmap, error) {
	if int(ref) >= len(s.maps) {
		return pmap{}, udferr.Corrupt("partition reference", "ECMA-167 3/8.8",
			"partition reference number "+strconv.Itoa(int(ref))+", the logical volume has "+
				strconv.Itoa(len(s.maps))+" partitions")
	}
	return s.maps[ref], nil
}

// rangeError is the *CorruptError of n blocks from block b that do not lie
// inside partition ref of length blocks (ECMA-167 3/8.8.1, 3/10.5.9).
func rangeError(ref uint16, b uint32, n, length uint64) error {
	return udferr.Corrupt("partition", "ECMA-167 3/8.8.1",
		strconv.FormatUint(n, 10)+" blocks from block "+strconv.FormatUint(uint64(b), 10)+
			" exceed partition "+strconv.Itoa(int(ref))+" of "+strconv.FormatUint(length, 10)+" blocks")
}

// locate maps logical block b of partition ref to a sector. In the
// metadata partition the block is mapped through the Metadata File, or the
// Mirror File when mirror is set or mirrorOnly (UDF 2.50 2.2.13); zero
// reports a block of a not allocated extent, which has no sector and reads
// as zeros.
func (s *space) locate(ref uint16, b uint32, mirror bool) (n uint64, zero bool, err error) {
	p, err := s.pmapOf(ref)
	if err != nil {
		return 0, false, err
	}
	if p.kind == pmapPhysical {
		if mirror {
			return 0, false, udferr.Corrupt("partition", "UDF 2.50 2.2.13",
				"partition "+strconv.Itoa(int(ref))+" is not a metadata partition and has no mirror")
		}
		if b >= p.length {
			return 0, false, rangeError(ref, b, 1, uint64(p.length))
		}
		return uint64(p.start) + uint64(b), false, nil
	}
	runs := s.meta.runs()
	if mirror {
		if s.meta.mirror == nil {
			return 0, false, udferr.Corrupt("Metadata Mirror File", "UDF 2.50 2.2.13",
				"the Metadata Mirror File entry fails verification")
		}
		runs = s.meta.mirror
	}
	return metaBlock(runs, b)
}

// findRun returns the index of the run holding byte off of the file, or
// len(runs) when off is beyond it (binary search, design 6.4).
func findRun(runs []run, off int64) int {
	return sort.Search(len(runs), func(i int) bool { return runs[i].fileOff+runs[i].length > off })
}

// metaBlock maps metadata block b, byte offset b * 2048 of the Metadata
// File (UDF 2.50 2.2.13), through runs.
func metaBlock(runs []run, b uint32) (n uint64, zero bool, err error) {
	off := int64(b) * sectorSize
	i := findRun(runs, off)
	if i == len(runs) {
		return 0, false, udferr.Corrupt("metadata partition", "UDF 2.50 2.2.13",
			"metadata block "+strconv.FormatUint(uint64(b), 10)+" is beyond the Metadata File of "+
				strconv.FormatInt(fileBlocks(runs), 10)+" blocks")
	}
	r := runs[i]
	if r.zero {
		return 0, true, nil
	}
	return r.sector + uint64((off-r.fileOff)/sectorSize), false, nil
}

// fileBlocks returns the number of blocks runs describe.
func fileBlocks(runs []run) int64 {
	if len(runs) == 0 {
		return 0
	}
	r := runs[len(runs)-1]
	return (r.fileOff + r.length) / sectorSize
}

// sectorOf returns the absolute sector of logical block b of partition ref
// (ECMA-167 4/7.1): start + b for a physical partition, where b must be
// below its length (3/8.8.1); for the metadata partition, the sector that
// byte offset b * 2048 of the Metadata File maps to (UDF 2.50 2.2.13), or
// of the Mirror File when mirrorOnly. A block of a not allocated extent has
// no sector: *CorruptError.
func (s *space) sectorOf(ref uint16, b uint32) (uint64, error) {
	return s.sectorOfFile(ref, b, false)
}

// sectorOfMirror is sectorOf through the Metadata Mirror File (UDF 2.50
// 2.2.13); for any other partition it is a *CorruptError.
func (s *space) sectorOfMirror(ref uint16, b uint32) (uint64, error) {
	return s.sectorOfFile(ref, b, true)
}

// sectorOfFile is sectorOf, through the Mirror File when mirror is set.
func (s *space) sectorOfFile(ref uint16, b uint32, mirror bool) (uint64, error) {
	n, zero, err := s.locate(ref, b, mirror)
	if err != nil {
		return 0, err
	}
	if zero {
		return 0, udferr.Corrupt("metadata partition", "ECMA-167 4/14.14.1.1",
			"metadata block "+strconv.FormatUint(uint64(b), 10)+" is in an extent that is not allocated")
	}
	return n, nil
}

// readDescriptor reads logical block b of partition ref and runs check on
// it with the expected Tag Location b: the logical block number within the
// partition, which in the metadata partition is the metadata block (ECMA-167
// 4/7.2.8; UDF 2.50 2.3.10 NOTE). A failed check is a *CorruptError carrying
// the block's offset; a not allocated metadata block reads as zeros and
// fails the check. In the metadata partition with the Duplicate Metadata
// Flag set, a block that was located and read but fails the check is read
// again through the Mirror File and checked again (UDF 2.50 2.2.13, design
// 6.4); both failing is a *CorruptError for what at UDF 2.50 2.2.13 joining
// both causes. With the flag clear the mirror shares the blocks and there is
// no retry. A block that cannot be located (out of range) or read (reader
// error, end of the image) is returned as that error, without a retry; what
// and section name the structure in read errors.
func (s *space) readDescriptor(ref uint16, b uint32, what, section string, check func(blk []byte, loc uint32) error) ([]byte, error) {
	blk, off, err := s.readBlock(ref, b, false, what, section)
	if err != nil {
		return nil, err
	}
	cerr := check(blk, b)
	if cerr == nil {
		return blk, nil
	}
	cerr = udferr.WithOffset(cerr, off)
	m := s.meta
	if m == nil || ref != m.ref || !m.duplicate || m.mirrorOnly || m.mirror == nil {
		return nil, cerr
	}
	mblk, moff, merr := s.readBlock(ref, b, true, what, section)
	if merr == nil {
		if merr = check(mblk, b); merr == nil {
			return mblk, nil
		}
		merr = udferr.WithOffset(merr, moff)
	} else if !isCorrupt(merr) {
		return nil, merr
	}
	return nil, &udferr.CorruptError{
		Structure: what, Section: "UDF 2.50 2.2.13", Offset: off,
		Reason: "metadata block " + strconv.FormatUint(uint64(b), 10) +
			" fails verification in the Metadata File and in the Metadata Mirror File",
		Err: errors.Join(cerr, merr),
	}
}

// readBlock locates and reads one block of partition ref, through the
// Mirror File when mirror is set; a not allocated metadata block reads as
// zeros. It also returns the block's byte offset, -1 when not allocated.
// A sector read whole is kept in the block cache and the cached copy is
// returned for it later; the caller must not change it. A failed read is
// not cached, so it is tried again next time.
func (s *space) readBlock(ref uint16, b uint32, mirror bool, what, section string) ([]byte, int64, error) {
	n, zero, err := s.locate(ref, b, mirror)
	if err != nil {
		return nil, -1, err
	}
	if zero {
		return make([]byte, sectorSize), -1, nil
	}
	if blk, ok := s.blocks.get(n); ok {
		return blk, offsetOf(n), nil
	}
	blk, err := s.vol.rd.readSectors(n, 1, what, section)
	if err == nil {
		s.blocks.add(n, blk)
	}
	return blk, offsetOf(n), err
}

// readBlocks reads n consecutive logical blocks from block b of partition
// ref without verification, for data that spans blocks (directory data),
// mapping them through the partition: contiguous in a physical partition,
// through the runs of the Metadata File (or the Mirror File when
// mirrorOnly) in the metadata partition, where not allocated blocks read as
// zeros (ECMA-167 4/14.14.1.1). All n blocks must lie in the partition
// (3/8.8.1; UDF 2.50 2.2.13); the caller bounds n (design 9).
func (s *space) readBlocks(ref uint16, b uint32, n int) ([]byte, error) {
	p, err := s.pmapOf(ref)
	if err != nil {
		return nil, err
	}
	if n < 0 {
		return nil, udferr.Corrupt("partition", "ECMA-167 3/8.8.1", "negative block count "+strconv.Itoa(n))
	}
	if p.kind == pmapPhysical {
		if uint64(b)+uint64(n) > uint64(p.length) {
			return nil, rangeError(ref, b, uint64(n), uint64(p.length))
		}
		return s.vol.rd.readSectors(uint64(p.start)+uint64(b), n, "partition", "ECMA-167 3/8.8.1")
	}
	runs := s.meta.runs()
	if total := fileBlocks(runs); uint64(b)+uint64(n) > uint64(total) {
		return nil, udferr.Corrupt("metadata partition", "UDF 2.50 2.2.13",
			strconv.Itoa(n)+" blocks from metadata block "+strconv.FormatUint(uint64(b), 10)+
				" exceed the Metadata File of "+strconv.FormatInt(total, 10)+" blocks")
	}
	out := make([]byte, 0, n*sectorSize)
	off := int64(b) * sectorSize
	for end := off + int64(n)*sectorSize; off < end; {
		r := runs[findRun(runs, off)]
		k := min(end, r.fileOff+r.length) - off
		if r.zero {
			out = append(out, make([]byte, k)...)
		} else {
			d, err := s.vol.rd.readSectors(r.sector+uint64((off-r.fileOff)/sectorSize), int(k/sectorSize),
				"metadata partition", "UDF 2.50 2.2.13")
			if err != nil {
				return nil, err
			}
			out = append(out, d...)
		}
		off += k
	}
	return out, nil
}

// physicalRange checks that the blocks holding length bytes from block b,
// [b, b + ceil(length / 2048)), lie in partition ref, which must be a
// physical partition: file data is recorded in physical space (UDF 2.50
// 2.3.10 NOTE). It returns the byte offset of block b in the image.
// Otherwise it is a *CorruptError (ECMA-167 3/8.8.1).
func (s *space) physicalRange(ref uint16, b uint32, length int64) (int64, error) {
	p, err := s.pmapOf(ref)
	if err != nil {
		return 0, err
	}
	if p.kind != pmapPhysical {
		return 0, udferr.Corrupt("partition", "UDF 2.50 2.3.10",
			"partition "+strconv.Itoa(int(ref))+" is a metadata partition; file data is recorded in physical space")
	}
	if length < 0 {
		return 0, udferr.Corrupt("partition", "ECMA-167 3/8.8.1", "negative length "+strconv.FormatInt(length, 10))
	}
	blocks := (uint64(length) + sectorSize - 1) / sectorSize
	if uint64(b)+blocks > uint64(p.length) {
		return 0, rangeError(ref, b, blocks, uint64(p.length))
	}
	return int64(uint64(p.start)+uint64(b)) * sectorSize, nil
}
