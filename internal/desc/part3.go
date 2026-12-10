package desc

import (
	"strconv"

	"github.com/gizzlepox/udf/internal/udferr"
)

// vdSize is the length of the Primary Volume Descriptor, Anchor Volume
// Descriptor Pointer, Volume Descriptor Pointer, Partition Descriptor and
// Terminating Descriptor (ECMA-167 figures 3/6, 3/8, 3/9, 3/11, 3/21).
const vdSize = 512

// need reports a CorruptError for the descriptor with tag identifier id when
// b holds fewer than n bytes; section names the descriptor's clause.
func need(b []byte, n int, id uint16, section string) error {
	if len(b) < n {
		return udferr.Corrupt(DescriptorName(id), section,
			strconv.Itoa(len(b))+" bytes, the descriptor needs "+strconv.Itoa(n))
	}
	return nil
}

// checkSized runs Check and then requires n bytes for the descriptor.
func checkSized(b []byte, id uint16, loc uint32, n int, section string) (Tag, error) {
	t, err := Check(b, id, loc)
	if err != nil {
		return Tag{}, err
	}
	return t, need(b, n, id, section)
}

// AVDP is an Anchor Volume Descriptor Pointer (ECMA-167 3/10.2; UDF 2.50
// 2.2.3).
type AVDP struct {
	Tag     Tag
	Main    ExtentAD // Main Volume Descriptor Sequence Extent (3/10.2.2)
	Reserve ExtentAD // Reserve Volume Descriptor Sequence Extent (3/10.2.3)
}

// VDP is a Volume Descriptor Pointer (ECMA-167 3/10.3).
type VDP struct {
	Tag  Tag
	VDSN uint32   // Volume Descriptor Sequence Number (3/10.3.2)
	Next ExtentAD // Next Volume Descriptor Sequence Extent (3/10.3.3)
}

// PVD is a Primary Volume Descriptor (ECMA-167 3/10.1; UDF 2.50 2.2.2). The
// dstring fields are kept as recorded and not decoded.
type PVD struct {
	Tag                 Tag
	VDSN                uint32    // Volume Descriptor Sequence Number (3/10.1.2)
	Number              uint32    // Primary Volume Descriptor Number (3/10.1.3)
	VolumeID            [32]byte  // Volume Identifier, dstring (3/10.1.4)
	VolSeq              uint16    // Volume Sequence Number (3/10.1.5)
	MaxVolSeq           uint16    // Maximum Volume Sequence Number (3/10.1.6)
	Level               uint16    // Interchange Level (3/10.1.7)
	MaxLevel            uint16    // Maximum Interchange Level (3/10.1.8)
	CharsetList         uint32    // Character Set List (3/10.1.9)
	MaxCharsetList      uint32    // Maximum Character Set List (3/10.1.10)
	VolumeSetID         [128]byte // Volume Set Identifier, dstring (3/10.1.11)
	DescCharset         Charspec  // Descriptor Character Set (3/10.1.12)
	ExplCharset         Charspec  // Explanatory Character Set (3/10.1.13)
	Abstract            ExtentAD  // Volume Abstract (3/10.1.14)
	Copyright           ExtentAD  // Volume Copyright Notice (3/10.1.15)
	AppID               EntityID  // Application Identifier (3/10.1.16)
	Recorded            Timestamp // Recording Date and Time (3/10.1.17)
	ImplID              EntityID  // Implementation Identifier (3/10.1.18)
	PredecessorLocation uint32    // Predecessor Volume Descriptor Sequence Location (3/10.1.20)
	Flags               uint16    // Flags (3/10.1.21)
}

// PD is a Partition Descriptor (ECMA-167 3/10.5; UDF 2.50 2.2.14).
type PD struct {
	Tag         Tag
	VDSN        uint32    // Volume Descriptor Sequence Number (3/10.5.2)
	Flags       uint16    // Partition Flags, bit 0 Allocation (3/10.5.3)
	Number      uint16    // Partition Number (3/10.5.4)
	Contents    EntityID  // Partition Contents, e.g. "+NSR03" (3/10.5.5)
	ContentsUse [128]byte // Partition Contents Use (3/10.5.6)
	AccessType  uint32    // Access Type (3/10.5.7)
	Start       uint32    // Partition Starting Location, a logical sector (3/10.5.8)
	Length      uint32    // Partition Length in logical sectors (3/10.5.9)
	ImplID      EntityID  // Implementation Identifier (3/10.5.10)
}

// PartitionMap is a partition map (ECMA-167 3/10.7; UDF 2.50 2.2.8 to
// 2.2.10). For a Type 1 map (3/10.7.2) TypeID is zero. For a Type 2 map
// VolSeq, Number and TypeID are read from the layout common to the UDF
// Type 2 maps (RBP 36, 38 and 4); Metadata is set when TypeID is
// "*UDF Metadata Partition" (UDF 2.50 2.2.10). For other map types only Type
// and Length are set.
type PartitionMap struct {
	Type     uint8        // Partition Map Type (3/10.7.1.1)
	Length   uint8        // Partition Map Length (3/10.7.1.2)
	VolSeq   uint16       // Volume Sequence Number
	Number   uint16       // Partition Number
	TypeID   EntityID     // Partition Type Identifier (UDF 2.50 2.2.8 to 2.2.10)
	Metadata *MetadataMap // non-nil for a Metadata Partition Map
}

// MetadataMap holds the fields of a Metadata Partition Map that follow the
// Partition Number (UDF 2.50 2.2.10).
type MetadataMap struct {
	File      uint32 // Metadata File Location (RBP 40)
	Mirror    uint32 // Metadata Mirror File Location (RBP 44)
	Bitmap    uint32 // Metadata Bitmap File Location (RBP 48)
	AllocUnit uint32 // Allocation Unit Size in blocks (RBP 52)
	AlignUnit uint16 // Alignment Unit Size in blocks (RBP 56)
	Flags     uint8  // Flags (RBP 58)
}

// Duplicate reports the Duplicate Metadata Flag, Flags bit 0: the Mirror File
// has its own allocation (UDF 2.50 2.2.10).
func (m MetadataMap) Duplicate() bool {
	return m.Flags&1 != 0
}

// MetadataPartitionID is the Partition Type Identifier of a Metadata
// Partition Map (UDF 2.50 2.2.10).
const MetadataPartitionID = "*UDF Metadata Partition"

// LVD is a Logical Volume Descriptor (ECMA-167 3/10.6; UDF 2.50 2.2.4). The
// dstring field is kept as recorded and not decoded.
type LVD struct {
	Tag             Tag
	VDSN            uint32    // Volume Descriptor Sequence Number (3/10.6.2)
	DescCharset     Charspec  // Descriptor Character Set (3/10.6.3)
	LogicalVolumeID [128]byte // Logical Volume Identifier, dstring (3/10.6.4)
	BlockSize       uint32    // Logical Block Size (3/10.6.5)
	Domain          EntityID  // Domain Identifier (3/10.6.6)
	FileSet         LongAD    // Logical Volume Contents Use: extent of the File Set Descriptor Sequence (4/3.1; UDF 2.50 2.2.4.4)
	MapTableLength  uint32    // Map Table Length (3/10.6.8)
	NumMaps         uint32    // Number of Partition Maps (3/10.6.9)
	ImplID          EntityID  // Implementation Identifier (3/10.6.10)
	ImplUse         [128]byte // Implementation Use (3/10.6.11)
	Integrity       ExtentAD  // Integrity Sequence Extent (3/10.6.12)
	Maps            []PartitionMap
}

// LVID is a Logical Volume Integrity Descriptor (ECMA-167 3/10.10; UDF 2.50
// 2.2.6).
type LVID struct {
	Tag           Tag
	Recorded      Timestamp    // Recording Date and Time (3/10.10.2)
	IntegrityType uint32       // 0 open, 1 close (3/10.10.3)
	Next          ExtentAD     // Next Integrity Extent (3/10.10.4)
	NumPartitions uint32       // N_P (3/10.10.6)
	ImplUseLength uint32       // L_IU (3/10.10.7)
	FreeSpace     []uint32     // Free Space Table (3/10.10.8)
	Size          []uint32     // Size Table (3/10.10.9)
	Impl          *LVIDImplUse // Implementation Use (3/10.10.10; UDF 2.50 2.2.6.4); nil when L_IU < 46
}

// LVIDImplUse is the Implementation Use field of a Logical Volume Integrity
// Descriptor as UDF structures it (UDF 2.50 2.2.6.4; UDF 1.02 2.2.6.4).
type LVIDImplUse struct {
	ImplID   EntityID // ImplementationID (RBP 0)
	Files    uint32   // Number of Files (RBP 32)
	Dirs     uint32   // Number of Directories (RBP 36)
	MinRead  uint16   // Minimum UDF Read Revision, BCD (RBP 40)
	MinWrite uint16   // Minimum UDF Write Revision, BCD (RBP 42)
	MaxWrite uint16   // Maximum UDF Write Revision, BCD (RBP 44)
}

// ParseAVDP decodes an Anchor Volume Descriptor Pointer recorded at logical
// sector loc (ECMA-167 3/10.2).
func ParseAVDP(b []byte, loc uint32) (AVDP, error) {
	t, err := checkSized(b, TagAVDP, loc, vdSize, "ECMA-167 3/10.2")
	if err != nil {
		return AVDP{}, err
	}
	return AVDP{Tag: t, Main: ParseExtentAD(b[16:]), Reserve: ParseExtentAD(b[24:])}, nil
}

// ParseVDP decodes a Volume Descriptor Pointer recorded at logical sector loc
// (ECMA-167 3/10.3).
func ParseVDP(b []byte, loc uint32) (VDP, error) {
	t, err := checkSized(b, TagVDP, loc, vdSize, "ECMA-167 3/10.3")
	if err != nil {
		return VDP{}, err
	}
	return VDP{Tag: t, VDSN: le.Uint32(b[16:]), Next: ParseExtentAD(b[20:])}, nil
}

// ParsePVD decodes a Primary Volume Descriptor recorded at logical sector loc
// (ECMA-167 3/10.1).
func ParsePVD(b []byte, loc uint32) (PVD, error) {
	t, err := checkSized(b, TagPVD, loc, vdSize, "ECMA-167 3/10.1")
	if err != nil {
		return PVD{}, err
	}
	p := PVD{
		Tag:                 t,
		VDSN:                le.Uint32(b[16:]),
		Number:              le.Uint32(b[20:]),
		VolSeq:              le.Uint16(b[56:]),
		MaxVolSeq:           le.Uint16(b[58:]),
		Level:               le.Uint16(b[60:]),
		MaxLevel:            le.Uint16(b[62:]),
		CharsetList:         le.Uint32(b[64:]),
		MaxCharsetList:      le.Uint32(b[68:]),
		DescCharset:         ParseCharspec(b[200:]),
		ExplCharset:         ParseCharspec(b[264:]),
		Abstract:            ParseExtentAD(b[328:]),
		Copyright:           ParseExtentAD(b[336:]),
		AppID:               ParseEntityID(b[344:]),
		Recorded:            ParseTimestamp(b[376:]),
		ImplID:              ParseEntityID(b[388:]),
		PredecessorLocation: le.Uint32(b[484:]),
		Flags:               le.Uint16(b[488:]),
	}
	copy(p.VolumeID[:], b[24:56])
	copy(p.VolumeSetID[:], b[72:200])
	return p, nil
}

// ParsePD decodes a Partition Descriptor recorded at logical sector loc
// (ECMA-167 3/10.5).
func ParsePD(b []byte, loc uint32) (PD, error) {
	t, err := checkSized(b, TagPD, loc, vdSize, "ECMA-167 3/10.5")
	if err != nil {
		return PD{}, err
	}
	p := PD{
		Tag:        t,
		VDSN:       le.Uint32(b[16:]),
		Flags:      le.Uint16(b[20:]),
		Number:     le.Uint16(b[22:]),
		Contents:   ParseEntityID(b[24:]),
		AccessType: le.Uint32(b[184:]),
		Start:      le.Uint32(b[188:]),
		Length:     le.Uint32(b[192:]),
		ImplID:     ParseEntityID(b[196:]),
	}
	copy(p.ContentsUse[:], b[56:184])
	return p, nil
}

// ParseLVD decodes a Logical Volume Descriptor recorded at logical sector loc
// (ECMA-167 3/10.6). It requires 440 + Map Table Length <= len(b) (3/10.6.8)
// and exactly Number of Partition Maps maps within the Map Table Length
// (3/10.6.13). A Type 1 map must have length 6 (3/10.7.2.2), a Type 2 map
// length 64 (3/10.7.3.2), any other map at least 2 (3/10.7.1.2).
func ParseLVD(b []byte, loc uint32) (LVD, error) {
	t, err := checkSized(b, TagLVD, loc, lvdHeader, "ECMA-167 3/10.6")
	if err != nil {
		return LVD{}, err
	}
	l := LVD{
		Tag:            t,
		VDSN:           le.Uint32(b[16:]),
		DescCharset:    ParseCharspec(b[20:]),
		BlockSize:      le.Uint32(b[212:]),
		Domain:         ParseEntityID(b[216:]),
		FileSet:        ParseLongAD(b[248:]),
		MapTableLength: le.Uint32(b[264:]),
		NumMaps:        le.Uint32(b[268:]),
		ImplID:         ParseEntityID(b[272:]),
		Integrity:      ParseExtentAD(b[432:]),
	}
	copy(l.LogicalVolumeID[:], b[84:212])
	copy(l.ImplUse[:], b[304:432])
	if uint64(l.MapTableLength) > uint64(len(b)-lvdHeader) {
		return LVD{}, udferr.Corrupt("Logical Volume Descriptor", "ECMA-167 3/10.6.8",
			"map table length "+strconv.FormatUint(uint64(l.MapTableLength), 10)+" exceeds the "+
				strconv.Itoa(len(b)-lvdHeader)+" bytes after byte 440")
	}
	l.Maps, err = parseMaps(b[lvdHeader:lvdHeader+int(l.MapTableLength)], l.NumMaps)
	if err != nil {
		return LVD{}, err
	}
	return l, nil
}

// lvdHeader is the byte position of the Partition Maps field of a Logical
// Volume Descriptor (ECMA-167 figure 3/15).
const lvdHeader = 440

// Partition map types and lengths (ECMA-167 3/10.7.2, 3/10.7.3).
const (
	mapType1    = 1
	mapType2    = 2
	mapType1Len = 6
	mapType2Len = 64
)

// parseMaps decodes n partition maps recorded contiguously in table, the
// Partition Maps field of length MT_L (ECMA-167 3/10.6.13).
func parseMaps(table []byte, n uint32) ([]PartitionMap, error) {
	var maps []PartitionMap
	off := 0
	for i := range n {
		if len(table)-off < 2 {
			return nil, udferr.Corrupt("Logical Volume Descriptor", "ECMA-167 3/10.6.13",
				"map table of "+strconv.Itoa(len(table))+" bytes ends before partition map "+
					strconv.FormatUint(uint64(i), 10)+" of "+strconv.FormatUint(uint64(n), 10))
		}
		typ, length := table[off], int(table[off+1])
		switch {
		case typ == mapType1 && length != mapType1Len:
			return nil, udferr.Corrupt("Type 1 Partition Map", "ECMA-167 3/10.7.2.2",
				"partition map "+strconv.FormatUint(uint64(i), 10)+" has length "+strconv.Itoa(length)+", want 6")
		case typ == mapType2 && length != mapType2Len:
			return nil, udferr.Corrupt("Type 2 Partition Map", "ECMA-167 3/10.7.3.2",
				"partition map "+strconv.FormatUint(uint64(i), 10)+" has length "+strconv.Itoa(length)+", want 64")
		case length < 2:
			return nil, udferr.Corrupt("partition map", "ECMA-167 3/10.7.1.2",
				"partition map "+strconv.FormatUint(uint64(i), 10)+" has length "+strconv.Itoa(length))
		}
		if len(table)-off < length {
			return nil, udferr.Corrupt("Logical Volume Descriptor", "ECMA-167 3/10.6.13",
				"partition map "+strconv.FormatUint(uint64(i), 10)+" of length "+strconv.Itoa(length)+
					" runs past the map table length "+strconv.Itoa(len(table)))
		}
		maps = append(maps, parseMap(table[off:off+length]))
		off += length
	}
	return maps, nil
}

// parseMap decodes one partition map whose length was validated.
func parseMap(m []byte) PartitionMap {
	pm := PartitionMap{Type: m[0], Length: m[1]}
	switch pm.Type {
	case mapType1: // ECMA-167 3/10.7.2
		pm.VolSeq = le.Uint16(m[2:])
		pm.Number = le.Uint16(m[4:])
	case mapType2: // UDF 2.50 2.2.8 to 2.2.10
		pm.TypeID = ParseEntityID(m[4:])
		pm.VolSeq = le.Uint16(m[36:])
		pm.Number = le.Uint16(m[38:])
		if pm.TypeID.Is(MetadataPartitionID) {
			pm.Metadata = &MetadataMap{
				File:      le.Uint32(m[40:]),
				Mirror:    le.Uint32(m[44:]),
				Bitmap:    le.Uint32(m[48:]),
				AllocUnit: le.Uint32(m[52:]),
				AlignUnit: le.Uint16(m[56:]),
				Flags:     m[58],
			}
		}
	}
	return pm
}

// ParseLVID decodes a Logical Volume Integrity Descriptor recorded at logical
// sector loc (ECMA-167 3/10.10). It requires 80 + 8 * N_P + L_IU <= len(b).
func ParseLVID(b []byte, loc uint32) (LVID, error) {
	t, err := checkSized(b, TagLVID, loc, lvidHeader, "ECMA-167 3/10.10")
	if err != nil {
		return LVID{}, err
	}
	l := LVID{
		Tag:           t,
		Recorded:      ParseTimestamp(b[16:]),
		IntegrityType: le.Uint32(b[28:]),
		Next:          ParseExtentAD(b[32:]),
		NumPartitions: le.Uint32(b[72:]),
		ImplUseLength: le.Uint32(b[76:]),
	}
	np, liu := uint64(l.NumPartitions), uint64(l.ImplUseLength)
	if lvidHeader+8*np+liu > uint64(len(b)) {
		return LVID{}, udferr.Corrupt("Logical Volume Integrity Descriptor", "ECMA-167 3/10.10",
			"80 + 8 * "+strconv.FormatUint(np, 10)+" partitions + "+strconv.FormatUint(liu, 10)+
				" bytes of implementation use exceed the "+strconv.Itoa(len(b))+" bytes available")
	}
	n := int(np)
	l.FreeSpace = make([]uint32, n)
	l.Size = make([]uint32, n)
	for i := range n {
		l.FreeSpace[i] = le.Uint32(b[lvidHeader+4*i:])
		l.Size[i] = le.Uint32(b[lvidHeader+4*n+4*i:])
	}
	if liu >= lvidImplUseSize {
		iu := b[lvidHeader+8*n:]
		l.Impl = &LVIDImplUse{
			ImplID:   ParseEntityID(iu[0:]),
			Files:    le.Uint32(iu[32:]),
			Dirs:     le.Uint32(iu[36:]),
			MinRead:  le.Uint16(iu[40:]),
			MinWrite: le.Uint16(iu[42:]),
			MaxWrite: le.Uint16(iu[44:]),
		}
	}
	return l, nil
}

// lvidHeader is the byte position of the Free Space Table of a Logical
// Volume Integrity Descriptor (ECMA-167 figure 3/22); lvidImplUseSize is the
// length of the fixed part of its UDF Implementation Use (UDF 2.50 2.2.6.4).
const (
	lvidHeader      = 80
	lvidImplUseSize = 46
)

// ParseTD decodes a Terminating Descriptor (ECMA-167 3/10.9 and 4/14.2)
// recorded at loc: a logical sector number in a Volume Descriptor Sequence,
// a logical block number in a File Set Descriptor Sequence.
func ParseTD(b []byte, loc uint32) (Tag, error) {
	return checkSized(b, TagTD, loc, vdSize, "ECMA-167 3/10.9")
}
