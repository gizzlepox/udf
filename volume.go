package udf

import (
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// Volume structure positions and identifiers.
const (
	// vrsStart is the first sector of the volume recognition area: the
	// first sector after byte 32767 (ECMA-167 2/8.3).
	vrsStart = 32768 / sectorSize
	// anchorSector is the anchor point every UDF volume uses besides N and
	// N minus 256 (ECMA-167 3/8.4.2.1; UDF 2.50 2.2.3).
	anchorSector = 256
	// domainUDF is the Domain Identifier of a UDF logical volume (UDF 2.50
	// 2.2.4.3).
	domainUDF = "*OSTA UDF Compliant"
	// maxReadRevision is the highest LVID Minimum UDF Read Revision
	// accepted (design section 4).
	maxReadRevision = 0x0260
)

// revisions are the UDF revisions of the LVD domain suffix that are read
// (design section 4; ECMA TR/112 Part 1 clause 5 lists them).
var revisions = []uint16{0x0102, 0x0150, 0x0200, 0x0201, 0x0250, 0x0260}

// volume is the verified volume structure of an image: the prevailing
// Primary Volume Descriptor, Logical Volume Descriptor and Partition
// Descriptors (ECMA-167 3/8.4.3) and the prevailing Logical Volume Integrity
// Descriptor (3/8.8.2).
type volume struct {
	rd          *reader
	anchor      uint64 // sector of the anchor used
	usedReserve bool   // the Reserve VDS was read (3/8.4.2.2)
	pvd         desc.PVD
	lvd         desc.LVD
	pds         map[uint16]desc.PD // by partition number
	lvid        *desc.LVID         // nil if none verified
	revision    uint16             // LVD domain revision, BCD (UDF 2.50 2.1.5.3)
}

// readVolume reads and verifies the volume structure by the rules of
// design section 6.2: the Volume Recognition Sequence (ECMA-167 2/8.3), an
// anchor (3/8.4.2.1), the main or else the reserve Volume Descriptor
// Sequence (3/8.4.2), the prevailing descriptors (3/8.4.3), the Logical
// Volume Integrity Sequence (3/8.8.2), the domain and the revision gate
// (UDF 2.50 2.2.4.3, 2.1.5.3, 2.2.6.4), the logical block size (2.2.4.2),
// and the partitions the partition maps reference (3/10.7.2, 3/10.5).
func readVolume(rd *reader) (*volume, error) {
	if err := checkVRS(rd); err != nil {
		return nil, err
	}
	avdp, at, err := findAnchor(rd)
	if err != nil {
		return nil, err
	}
	v := &volume{rd: rd, anchor: at}
	v.pvd, v.lvd, v.pds, err = readSequence(rd, avdp.Main)
	if isCorrupt(err) {
		if avdp.Reserve.Length == 0 || avdp.Reserve == avdp.Main {
			return nil, err
		}
		var rerr error
		v.pvd, v.lvd, v.pds, rerr = readSequence(rd, avdp.Reserve)
		if isCorrupt(rerr) {
			return nil, &udferr.CorruptError{
				Structure: "Volume Descriptor Sequence", Section: "ECMA-167 3/8.4.2.2",
				Offset: offsetOf(uint64(avdp.Main.Location)),
				Reason: "the main and the reserve sequence fail verification",
				Err:    errors.Join(err, rerr),
			}
		}
		v.usedReserve, err = true, rerr
	}
	if err != nil {
		return nil, err
	}

	// UDF 2.50 2.2.4.3 NOTE: without "*OSTA UDF Compliant" an implementation
	// may deny the user access to the logical volume. An all zero field,
	// which 2.2.4.3 says is ignored, is denied too: it carries no revision
	// for the gate.
	if !v.lvd.Domain.Is(domainUDF) {
		return nil, fmt.Errorf("%w: logical volume domain %q, want %q (UDF 2.50 2.2.4.3)",
			ErrNotUDF, v.lvd.Domain.String(), domainUDF)
	}
	// A damaged integrity sequence does not fail the volume; the last LVID
	// verified before the damage still feeds the revision gate (design 6.2).
	v.lvid, err = readLVID(rd, v.lvd.Integrity)
	if err != nil && !isCorrupt(err) {
		return nil, err
	}
	if v.revision, err = checkRevision(v.lvd, v.lvid); err != nil {
		return nil, err
	}
	if v.lvd.BlockSize != sectorSize {
		return nil, &UnsupportedError{Feature: "logical block size", Section: "UDF 2.50 2.2.4.2"}
	}
	if err := v.checkPartitions(); err != nil {
		return nil, err
	}
	return v, nil
}

// checkPartitions verifies the volume set and the partitions of the logical
// volume. A Volume Sequence Number other than 1 in the PVD, or a partition
// map on another volume, is a multi-volume set (ECMA-167 3/8.6). The
// Partition Descriptor of every partition a Type 1 or Metadata Partition Map
// references (present, checked by readSequence) must have contents +NSR02 or
// +NSR03 (3/10.5.5) and lie inside the image (3/8.7). Other map types are
// left to the partition layer.
func (v *volume) checkPartitions() error {
	multi := &UnsupportedError{Feature: "multi-volume set", Section: "ECMA-167 3/8.6"}
	if v.pvd.VolSeq != 1 {
		return multi
	}
	for _, m := range v.lvd.Maps {
		if !physicalMap(m) {
			continue
		}
		if m.VolSeq != v.pvd.VolSeq {
			return multi
		}
		pd := v.pds[m.Number]
		if !pd.Contents.Is("+NSR02") && !pd.Contents.Is("+NSR03") {
			return &UnsupportedError{Feature: "partition contents", Section: "ECMA-167 3/10.5.5"}
		}
		if end := uint64(pd.Start) + uint64(pd.Length); end > v.rd.sectors {
			return &udferr.CorruptError{
				Structure: "Partition Descriptor", Section: "ECMA-167 3/8.7",
				Offset: offsetOf(uint64(pd.Tag.Location)),
				Reason: "partition " + strconv.Itoa(int(pd.Number)) + " ends at sector " +
					strconv.FormatUint(end, 10) + ", the image has " + strconv.FormatUint(v.rd.sectors, 10) +
					" sectors (truncated image)",
				Err: io.ErrUnexpectedEOF,
			}
		}
	}
	return nil
}

// physicalMap reports whether partition map m is a Type 1 map (ECMA-167
// 3/10.7.2) or a Metadata Partition Map (UDF 2.50 2.2.10), the maps whose
// Partition Number this layer checks.
func physicalMap(m desc.PartitionMap) bool {
	return m.Type == 1 || m.Metadata != nil
}

// readSequence reads the Volume Descriptor Sequence of ext, selects the
// prevailing descriptors and requires a Partition Descriptor for every
// partition a Type 1 or Metadata Partition Map references (ECMA-167
// 3/10.7.2.4), so that a sequence lacking one falls back to the reserve
// like any other damage.
func readSequence(rd *reader, ext desc.ExtentAD) (desc.PVD, desc.LVD, map[uint16]desc.PD, error) {
	res, err := readVDS(rd, ext)
	if err != nil {
		return desc.PVD{}, desc.LVD{}, nil, err
	}
	pvd, lvd, pds, err := prevailing(res)
	if err != nil {
		return desc.PVD{}, desc.LVD{}, nil, err
	}
	for i, m := range lvd.Maps {
		if _, ok := pds[m.Number]; physicalMap(m) && !ok {
			return desc.PVD{}, desc.LVD{}, nil, &udferr.CorruptError{
				Structure: "Logical Volume Descriptor", Section: "ECMA-167 3/10.7.2.4",
				Offset: offsetOf(uint64(lvd.Tag.Location)),
				Reason: "partition map " + strconv.Itoa(i) + " references partition " +
					strconv.Itoa(int(m.Number)) + ", which has no Partition Descriptor",
			}
		}
	}
	return pvd, lvd, pds, nil
}

// isCorrupt reports whether err is a verification failure, as opposed to
// nil, a reader error or an unsupported or foreign volume.
func isCorrupt(err error) bool {
	var ce *udferr.CorruptError
	return errors.As(err, &ce)
}

// checkVRS verifies the Volume Recognition Sequence (ECMA-167 2/8.3.1;
// UDF 2.50 2.1.7): Volume Structure Descriptors from sector 16, one per
// sector, ended by the first sector that is not a valid descriptor (2/8.3.1
// Note 1) or by the image end, at most 64 sectors (design 9). It requires an
// extended area, BEA01 (2/9.2), holding NSR02 or NSR03 (3/9.1) and closed by
// TEA01 (2/9.3); CD001 descriptors may precede it (2/8.3.1.1). Otherwise it
// returns ErrNotUDF.
func checkVRS(rd *reader) error {
	inExtended, nsr := false, false
	for i := range uint64(maxVRSSectors) {
		b, err := rd.readSectors(vrsStart+i, 1, "Volume Structure Descriptor", "ECMA-167 2/8.3.1")
		if isCorrupt(err) {
			break // the image ends inside the sequence
		}
		if err != nil {
			return err
		}
		vsd, ok := desc.ParseVSD(b)
		if !ok {
			break
		}
		switch vsd.ID {
		case "BEA01":
			inExtended, nsr = true, false
		case "NSR02", "NSR03":
			nsr = nsr || inExtended
		case "TEA01":
			if inExtended && nsr {
				return nil
			}
			inExtended = false
		}
	}
	return fmt.Errorf("%w: no extended area with an NSR02 or NSR03 descriptor in the volume recognition sequence (ECMA-167 2/8.3.1, 3/9.1)", ErrNotUDF)
}

// findAnchor returns the first Anchor Volume Descriptor Pointer that
// verifies (tag 2, Tag Location equal to its sector, ECMA-167 3/10.2) at
// sector 256, N minus 256 or N, where N is the last sector of the image
// (3/8.4.2.1; UDF 2.50 2.2.3), and its sector. The anchor at 512 of unclosed
// sequential media is not used. None: ErrNotUDF.
func findAnchor(rd *reader) (desc.AVDP, uint64, error) {
	if rd.sectors > 0 {
		last := rd.sectors - 1
		points := []uint64{anchorSector}
		if last >= anchorSector {
			points = append(points, last-anchorSector)
		}
		points = append(points, last)
		for i, n := range points {
			if n > last || n > math.MaxUint32 || slices.Contains(points[:i], n) {
				continue
			}
			b, err := rd.readSectors(n, 1, "Anchor Volume Descriptor Pointer", "ECMA-167 3/8.4.2.1")
			if err != nil {
				return desc.AVDP{}, 0, err
			}
			if a, err := desc.ParseAVDP(b, uint32(n)); err == nil {
				return a, n, nil
			}
		}
	}
	return desc.AVDP{}, 0, fmt.Errorf("%w: no Anchor Volume Descriptor Pointer at sector 256, N minus 256 or N (ECMA-167 3/8.4.2.1)", ErrNotUDF)
}

// vdsResult holds the descriptors of one Volume Descriptor Sequence in
// recording order; count is the number of descriptors read, Volume
// Descriptor Pointers and the Terminating Descriptor included.
type vdsResult struct {
	pvds  []desc.PVD
	pds   []desc.PD
	lvds  []desc.LVD
	count int
}

// spans records the sector ranges a sequence walk has read, to detect a
// pointer back into them. It holds one range per extent followed.
type spans [][2]uint64 // [start, end)

// has reports whether sector n was read.
func (s spans) has(n uint64) bool {
	for _, r := range s {
		if n >= r[0] && n < r[1] {
			return true
		}
	}
	return false
}

// extentSectors returns the first sector and the end (exclusive) of ext;
// a partial last sector counts as a sector (ECMA-167 3/7.1).
func extentSectors(ext desc.ExtentAD) (start, end uint64) {
	start = uint64(ext.Location)
	return start, start + (uint64(ext.Length)+sectorSize-1)/sectorSize
}

// isZero reports whether b is all #00 bytes: an unrecorded sector.
func isZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// limitError is the CorruptError of an exceeded limit of design section 9.
func limitError(structure, section string, sector uint64) error {
	return &udferr.CorruptError{Structure: structure, Section: section, Offset: offsetOf(sector), Reason: "limit"}
}

// loopError is the CorruptError of a pointer back into sectors already read.
func loopError(structure, section string, sector uint64) error {
	return &udferr.CorruptError{
		Structure: structure, Section: section, Offset: offsetOf(sector),
		Reason: "sector " + strconv.FormatUint(sector, 10) + " is reached twice (loop)",
	}
}

// readVDS reads the Volume Descriptor Sequence that starts with extent ext
// (ECMA-167 3/8.4.2, figure 3/4). Sectors are read in order; a Terminating
// Descriptor (3/10.9) or an unrecorded sector ends the sequence, as does the
// end of an extent; a Volume Descriptor Pointer (3/10.3) continues it at its
// Next Volume Descriptor Sequence Extent, or ends it when that has length 0.
// Every recorded sector must hold a volume descriptor that verifies (design
// 6.1); anything else is a *CorruptError. At most 64 pointers and 4096
// descriptors are read (design 9), and a pointer back into sectors already
// read is a loop.
func readVDS(rd *reader, ext desc.ExtentAD) (*vdsResult, error) {
	const what, section = "Volume Descriptor Sequence", "ECMA-167 3/8.4.2"
	res := &vdsResult{}
	n, end := extentSectors(ext)
	seen := spans{{n, n}}
	vdps := 0
	for n < end {
		if seen.has(n) {
			return nil, loopError(what, "ECMA-167 3/10.3.3", n)
		}
		seen[len(seen)-1][1] = n + 1
		b, err := rd.readSectors(n, 1, what, section)
		if err != nil {
			return nil, err
		}
		if isZero(b) {
			return res, nil
		}
		if res.count == maxVDSDescriptors {
			return nil, limitError(what, section, n)
		}
		res.count++
		next, done, err := res.add(b, n)
		if err != nil {
			return nil, udferr.WithOffset(err, offsetOf(n))
		}
		switch {
		case done:
			return res, nil
		case next != nil:
			vdps++
			if vdps > maxVDPs {
				return nil, limitError(what, "ECMA-167 3/10.3", n)
			}
			n, end = extentSectors(*next)
			seen = append(seen, [2]uint64{n, n})
		default:
			n++
		}
	}
	return res, nil
}

// add verifies the descriptor b recorded at sector n and records it. It
// returns the next extent for a Volume Descriptor Pointer with a non-zero
// extent, and done for a Terminating Descriptor or a pointer to nothing.
func (res *vdsResult) add(b []byte, n uint64) (next *desc.ExtentAD, done bool, err error) {
	if n > math.MaxUint32 {
		return nil, false, udferr.Corrupt("Volume Descriptor Sequence", "ECMA-167 3/7.2.8",
			"sector "+strconv.FormatUint(n, 10)+" cannot be a Tag Location")
	}
	loc := uint32(n)
	tag, err := desc.ParseTag(b)
	if err != nil {
		return nil, false, err
	}
	switch tag.ID {
	case desc.TagPVD:
		p, err := desc.ParsePVD(b, loc)
		res.pvds = append(res.pvds, p)
		return nil, false, err
	case desc.TagPD:
		p, err := desc.ParsePD(b, loc)
		res.pds = append(res.pds, p)
		return nil, false, err
	case desc.TagLVD:
		l, err := desc.ParseLVD(b, loc)
		res.lvds = append(res.lvds, l)
		return nil, false, err
	case desc.TagIUVD, desc.TagUSD:
		// Verified only (design 5: ECMA-167 3/10.4, 3/10.8 are P).
		_, err := desc.Check(b, tag.ID, loc)
		return nil, false, err
	case desc.TagVDP:
		p, err := desc.ParseVDP(b, loc)
		if err != nil {
			return nil, false, err
		}
		if p.Next.Length == 0 { // 3/10.3.3: no further extent
			return nil, true, nil
		}
		return &p.Next, false, nil
	case desc.TagTD:
		_, err := desc.ParseTD(b, loc)
		return nil, err == nil, err
	default:
		return nil, false, udferr.Corrupt("Volume Descriptor Sequence", "ECMA-167 3/8.4.2",
			desc.DescriptorName(tag.ID)+" (tag "+strconv.Itoa(int(tag.ID))+") is not a volume descriptor")
	}
}

// prevailing selects the prevailing instance of each class of descriptors
// (ECMA-167 3/8.4.3): the one with the highest Volume Descriptor Sequence
// Number, the first on a tie (equal numbers mean equal contents, 3/8.4.1).
// UDF allows exactly one prevailing Primary Volume Descriptor and one
// prevailing Logical Volume Descriptor (UDF 2.50 2): a second volume
// identity or logical volume is an *UnsupportedError. A sequence without a
// Primary Volume Descriptor (3/8.4.1) or a Logical Volume Descriptor is a
// *CorruptError. Partition Descriptors prevail per Partition Number.
func prevailing(res *vdsResult) (desc.PVD, desc.LVD, map[uint16]desc.PD, error) {
	if len(res.pvds) == 0 {
		return desc.PVD{}, desc.LVD{}, nil, udferr.Corrupt("Volume Descriptor Sequence", "ECMA-167 3/8.4.1",
			"no Primary Volume Descriptor")
	}
	if len(res.lvds) == 0 {
		return desc.PVD{}, desc.LVD{}, nil, udferr.Corrupt("Volume Descriptor Sequence", "UDF 2.50 2",
			"no Logical Volume Descriptor")
	}
	pvd := res.pvds[0]
	for i := 1; i < len(res.pvds); i++ {
		p := &res.pvds[i]
		if p.VolumeID != pvd.VolumeID || p.VolumeSetID != pvd.VolumeSetID || p.DescCharset != pvd.DescCharset {
			return desc.PVD{}, desc.LVD{}, nil, &UnsupportedError{Feature: "multiple volume identities", Section: "UDF 2.50 2"}
		}
		if p.VDSN > pvd.VDSN {
			pvd = *p
		}
	}
	lvd := res.lvds[0]
	for i := 1; i < len(res.lvds); i++ {
		l := &res.lvds[i]
		if l.LogicalVolumeID != lvd.LogicalVolumeID || l.DescCharset != lvd.DescCharset {
			return desc.PVD{}, desc.LVD{}, nil, &UnsupportedError{Feature: "multiple logical volumes", Section: "UDF 2.50 2"}
		}
		if l.VDSN > lvd.VDSN {
			lvd = *l
		}
	}
	pds := make(map[uint16]desc.PD, len(res.pds))
	for i := range res.pds {
		p := &res.pds[i]
		if q, ok := pds[p.Number]; !ok || p.VDSN > q.VDSN {
			pds[p.Number] = *p
		}
	}
	return pvd, lvd, pds, nil
}

// readLVID reads the Logical Volume Integrity Sequence that starts with
// extent ext and returns the prevailing descriptor (ECMA-167 3/8.8.2): the
// last Logical Volume Integrity Descriptor (3/10.10) processed, where
// processing stops at an unrecorded sector, a Terminating Descriptor
// (3/10.9) or the end of the last extent, and continues after a descriptor
// with a Next Integrity Extent (3/10.10.4) at that extent. An extent of
// length 0 yields nil. At most 64 extents are followed (design 9); a
// pointer back into sectors already read is a loop. Any descriptor that
// fails verification is a *CorruptError; it is returned together with the
// last LVID verified before it (nil if none), which was processed and so
// stays the best known prevailing descriptor.
func readLVID(rd *reader, ext desc.ExtentAD) (*desc.LVID, error) {
	const what, section = "Logical Volume Integrity Sequence", "ECMA-167 3/8.8.2"
	var last *desc.LVID
	var seen spans
	for extents := 0; ext.Length != 0; extents++ {
		n, end := extentSectors(ext)
		if extents == maxLVIDExtents {
			return last, limitError(what, section, n)
		}
		seen = append(seen, [2]uint64{n, n})
		ext = desc.ExtentAD{}
		for ; n < end && ext.Length == 0; n++ {
			if seen.has(n) {
				return last, loopError(what, "ECMA-167 3/10.10.4", n)
			}
			seen[len(seen)-1][1] = n + 1
			b, err := rd.readSectors(n, 1, what, section)
			if err != nil {
				return last, err
			}
			if isZero(b) {
				return last, nil
			}
			l, done, err := integrityDescriptor(b, n)
			if err != nil {
				return last, udferr.WithOffset(err, offsetOf(n))
			}
			if done {
				return last, nil
			}
			last, ext = l, l.Next
		}
	}
	return last, nil
}

// integrityDescriptor verifies the descriptor b of a Logical Volume
// Integrity Sequence recorded at sector n: an LVID, or a Terminating
// Descriptor (done).
func integrityDescriptor(b []byte, n uint64) (l *desc.LVID, done bool, err error) {
	if n > math.MaxUint32 {
		return nil, false, udferr.Corrupt("Logical Volume Integrity Sequence", "ECMA-167 3/7.2.8",
			"sector "+strconv.FormatUint(n, 10)+" cannot be a Tag Location")
	}
	tag, err := desc.ParseTag(b)
	if err != nil {
		return nil, false, err
	}
	switch tag.ID {
	case desc.TagLVID:
		v, err := desc.ParseLVID(b, uint32(n))
		if err != nil {
			return nil, false, err
		}
		return &v, false, nil
	case desc.TagTD:
		_, err := desc.ParseTD(b, uint32(n))
		return nil, err == nil, err
	default:
		return nil, false, udferr.Corrupt("Logical Volume Integrity Sequence", "ECMA-167 3/8.8.2",
			desc.DescriptorName(tag.ID)+" (tag "+strconv.Itoa(int(tag.ID))+") is not an integrity descriptor")
	}
}

// checkRevision applies the revision gate of design section 4: the UDF
// revision of the LVD Domain Identifier suffix (UDF 2.50 2.1.5.3) must be
// 1.02, 1.50, 2.00, 2.01, 2.50 or 2.60, and the Minimum UDF Read Revision of
// a verified LVID (UDF 2.50 2.2.6.4) at most 2.60. It returns the domain
// revision; a failed gate is an *UnsupportedError carrying the revision.
func checkRevision(lvd desc.LVD, lvid *desc.LVID) (uint16, error) {
	rev := lvd.Domain.UDFRevision()
	if !slices.Contains(revisions, rev) {
		return 0, &UnsupportedError{Feature: "UDF revision", Section: "UDF 2.50 2.1.5.3", Revision: rev}
	}
	if lvid != nil && lvid.Impl != nil && lvid.Impl.MinRead > maxReadRevision {
		return 0, &UnsupportedError{Feature: "minimum UDF read revision", Section: "UDF 2.50 2.2.6.4", Revision: lvid.Impl.MinRead}
	}
	return rev, nil
}
