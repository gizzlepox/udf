package desc

import (
	"strconv"

	"github.com/gizzlepox/udf/internal/udferr"
)

// FSD is a File Set Descriptor (ECMA-167 4/14.1; UDF 2.50 2.3.2). The
// dstring and charspec fields are not decoded (design 3.3, quirk 3).
type FSD struct {
	Tag               Tag
	Recorded          Timestamp // Recording Date and Time (4/14.1.2)
	Level             uint16    // Interchange Level (4/14.1.3)
	MaxLevel          uint16    // Maximum Interchange Level (4/14.1.4)
	CharsetList       uint32    // Character Set List (4/14.1.5)
	MaxCharsetList    uint32    // Maximum Character Set List (4/14.1.6)
	FileSetNumber     uint32    // File Set Number (4/14.1.7)
	FileSetDescNumber uint32    // File Set Descriptor Number (4/14.1.8)
	Root              LongAD    // Root Directory ICB (4/14.1.15)
	Domain            EntityID  // Domain Identifier (4/14.1.16)
	Next              LongAD    // Next Extent (4/14.1.17)
	StreamDir         LongAD    // System Stream Directory ICB (4/14.1.18)
}

// ParseFSD decodes a File Set Descriptor recorded at logical block loc
// (ECMA-167 4/14.1).
func ParseFSD(b []byte, loc uint32) (FSD, error) {
	t, err := checkSized(b, TagFSD, loc, fsdSize, "ECMA-167 4/14.1")
	if err != nil {
		return FSD{}, err
	}
	return FSD{
		Tag:               t,
		Recorded:          ParseTimestamp(b[16:]),
		Level:             le.Uint16(b[28:]),
		MaxLevel:          le.Uint16(b[30:]),
		CharsetList:       le.Uint32(b[32:]),
		MaxCharsetList:    le.Uint32(b[36:]),
		FileSetNumber:     le.Uint32(b[40:]),
		FileSetDescNumber: le.Uint32(b[44:]),
		Root:              ParseLongAD(b[400:]),
		Domain:            ParseEntityID(b[416:]),
		Next:              ParseLongAD(b[448:]),
		StreamDir:         ParseLongAD(b[464:]),
	}, nil
}

// fsdSize is the length of a File Set Descriptor (ECMA-167 figure 4/9).
const fsdSize = 512

// ICBTag is an icbtag (ECMA-167 4/14.6; UDF 2.50 2.3.5).
type ICBTag struct {
	PriorEntries  uint32 // Prior Recorded Number of Direct Entries (4/14.6.1)
	Strategy      uint16 // Strategy Type (4/14.6.2)
	StrategyParam uint16 // Strategy Parameter, 2 bytes read as a Uint16 (4/14.6.3)
	MaxEntries    uint16 // Maximum Number of Entries (4/14.6.4)
	FileType      uint8  // File Type (4/14.6.6)
	Parent        LBAddr // Parent ICB Location (4/14.6.7)
	Flags         uint16 // Flags (4/14.6.8)
}

// ParseICBTag decodes the 20-byte icbtag at b[0]. b must hold at least 20
// bytes.
func ParseICBTag(b []byte) ICBTag {
	return ICBTag{
		PriorEntries:  le.Uint32(b[0:]),
		Strategy:      le.Uint16(b[4:]),
		StrategyParam: le.Uint16(b[6:]),
		MaxEntries:    le.Uint16(b[8:]),
		FileType:      b[11],
		Parent:        ParseLBAddr(b[12:]),
		Flags:         le.Uint16(b[18:]),
	}
}

// Form returns the allocation descriptor form, Flags bits 0 to 2 (ECMA-167
// 4/14.6.8): FormShort, FormLong, FormExt, FormEmbedded, or 4 to 7
// (reserved).
func (t ICBTag) Form() int {
	return int(t.Flags & 7)
}

// Entry is a File Entry (ECMA-167 4/14.9; UDF 2.50 2.3.6) or an Extended
// File Entry (ECMA-167 4/14.17; UDF 2.50 2.3.6). ObjectSize, Creation and
// StreamDir exist only in an Extended File Entry and are zero otherwise.
type Entry struct {
	Tag            Tag
	ICB            ICBTag
	UID            uint32    // Uid (4/14.9.3)
	GID            uint32    // Gid (4/14.9.4)
	Permissions    uint32    // Permissions (4/14.9.5)
	LinkCount      uint16    // File Link Count (4/14.9.6)
	InfoLength     uint64    // Information Length (4/14.9.10)
	ObjectSize     uint64    // Object Size (4/14.17.11)
	BlocksRecorded uint64    // Logical Blocks Recorded (4/14.9.11)
	Access         Timestamp // Access Date and Time (4/14.9.12)
	Modification   Timestamp // Modification Date and Time (4/14.9.13)
	Creation       Timestamp // Creation Date and Time (4/14.17.15)
	Attribute      Timestamp // Attribute Date and Time (4/14.9.14)
	Checkpoint     uint32    // Checkpoint (4/14.9.15)
	EAICB          LongAD    // Extended Attribute ICB (4/14.9.16)
	StreamDir      LongAD    // Stream Directory ICB (4/14.17.19)
	ImplID         EntityID  // Implementation Identifier (4/14.9.17)
	UniqueID       uint64    // Unique Id (4/14.9.18)
	LenEA          uint32    // L_EA (4/14.9.19)
	LenAD          uint32    // L_AD (4/14.9.20)
	Extended       bool      // true for an Extended File Entry (tag 266)
	AD             []byte    // the L_AD bytes of the Allocation Descriptors field (4/14.9.22), a copy
}

// Header sizes of the entries: the byte position of the Extended Attributes
// field (ECMA-167 4/14.9.21, 4/14.17.24).
const (
	feHeader  = 176
	efeHeader = 216
)

// ParseEntry decodes a File Entry (tag 261) or an Extended File Entry (tag
// 266) recorded at logical block loc. The header (176 or 216 bytes), L_EA
// and L_AD must fit in b (ECMA-167 4/14.9, 4/14.17). AD holds the L_AD bytes
// that follow the L_EA bytes of extended attributes (4/14.9.22, 4/14.17.25).
func ParseEntry(b []byte, loc uint32) (Entry, error) {
	id, header, section := TagFE, feHeader, "ECMA-167 4/14.9"
	if len(b) >= 2 && le.Uint16(b) == TagEFE {
		id, header, section = TagEFE, efeHeader, "ECMA-167 4/14.17"
	}
	t, err := checkSized(b, id, loc, header, section)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{
		Tag:         t,
		ICB:         ParseICBTag(b[16:]),
		UID:         le.Uint32(b[36:]),
		GID:         le.Uint32(b[40:]),
		Permissions: le.Uint32(b[44:]),
		LinkCount:   le.Uint16(b[48:]),
		InfoLength:  le.Uint64(b[56:]),
		Extended:    id == TagEFE,
	}
	if e.Extended { // figure 4/48
		e.ObjectSize = le.Uint64(b[64:])
		e.BlocksRecorded = le.Uint64(b[72:])
		e.Access = ParseTimestamp(b[80:])
		e.Modification = ParseTimestamp(b[92:])
		e.Creation = ParseTimestamp(b[104:])
		e.Attribute = ParseTimestamp(b[116:])
		e.Checkpoint = le.Uint32(b[128:])
		e.EAICB = ParseLongAD(b[136:])
		e.StreamDir = ParseLongAD(b[152:])
		e.ImplID = ParseEntityID(b[168:])
		e.UniqueID = le.Uint64(b[200:])
		e.LenEA = le.Uint32(b[208:])
		e.LenAD = le.Uint32(b[212:])
	} else { // figure 4/21
		e.BlocksRecorded = le.Uint64(b[64:])
		e.Access = ParseTimestamp(b[72:])
		e.Modification = ParseTimestamp(b[84:])
		e.Attribute = ParseTimestamp(b[96:])
		e.Checkpoint = le.Uint32(b[108:])
		e.EAICB = ParseLongAD(b[112:])
		e.ImplID = ParseEntityID(b[128:])
		e.UniqueID = le.Uint64(b[160:])
		e.LenEA = le.Uint32(b[168:])
		e.LenAD = le.Uint32(b[172:])
	}
	end := uint64(header) + uint64(e.LenEA) + uint64(e.LenAD)
	if end > uint64(len(b)) {
		return Entry{}, udferr.Corrupt(DescriptorName(id), section,
			strconv.Itoa(header)+" + L_EA "+strconv.FormatUint(uint64(e.LenEA), 10)+" + L_AD "+
				strconv.FormatUint(uint64(e.LenAD), 10)+" exceed the "+strconv.Itoa(len(b))+" bytes available")
	}
	start := header + int(e.LenEA)
	e.AD = append([]byte{}, b[start:int(end)]...)
	return e, nil
}

// IE is an Indirect Entry (ECMA-167 4/14.7).
type IE struct {
	Tag      Tag
	ICB      ICBTag // ICB Tag (4/14.7.2)
	Indirect LongAD // Indirect ICB (4/14.7.3)
}

// ParseIE decodes an Indirect Entry recorded at logical block loc (ECMA-167
// 4/14.7).
func ParseIE(b []byte, loc uint32) (IE, error) {
	t, err := checkSized(b, TagIE, loc, ieSize, "ECMA-167 4/14.7")
	if err != nil {
		return IE{}, err
	}
	return IE{Tag: t, ICB: ParseICBTag(b[16:]), Indirect: ParseLongAD(b[36:])}, nil
}

// Lengths of the Indirect Entry and the Terminal Entry (ECMA-167 figures
// 4/19 and 4/20).
const (
	ieSize = 52
	teSize = 36
)

// ParseTE decodes a Terminal Entry recorded at logical block loc (ECMA-167
// 4/14.8). Only its tag is returned.
func ParseTE(b []byte, loc uint32) (Tag, error) {
	return checkSized(b, TagTE, loc, teSize, "ECMA-167 4/14.8")
}

// AED is an Allocation Extent Descriptor (ECMA-167 4/14.5; UDF 2.50 2.3.11).
type AED struct {
	Tag      Tag
	Previous uint32 // Previous Allocation Extent Location (4/14.5.2)
	LenAD    uint32 // L_AD (4/14.5.3)
	AD       []byte // the L_AD bytes after the 24-byte descriptor (UDF 2.50 2.3.11), a copy
}

// ParseAED decodes an Allocation Extent Descriptor recorded at logical block
// loc. Its allocation descriptors follow the 24-byte descriptor and must fit
// in b: 24 + L_AD <= len(b) (ECMA-167 4/14.5.3; UDF 2.50 2.3.11).
func ParseAED(b []byte, loc uint32) (AED, error) {
	t, err := checkSized(b, TagAED, loc, aedHeader, "ECMA-167 4/14.5")
	if err != nil {
		return AED{}, err
	}
	a := AED{Tag: t, Previous: le.Uint32(b[16:]), LenAD: le.Uint32(b[20:])}
	if uint64(aedHeader)+uint64(a.LenAD) > uint64(len(b)) {
		return AED{}, udferr.Corrupt("Allocation Extent Descriptor", "ECMA-167 4/14.5.3",
			"24 + L_AD "+strconv.FormatUint(uint64(a.LenAD), 10)+" exceed the "+
				strconv.Itoa(len(b))+" bytes available")
	}
	a.AD = append([]byte{}, b[aedHeader:aedHeader+int(a.LenAD)]...)
	return a, nil
}

// aedHeader is the length of an Allocation Extent Descriptor, after which its
// allocation descriptors start (ECMA-167 figure 4/14; UDF 2.50 2.3.11).
const aedHeader = 24

// File characteristics bits (ECMA-167 4/14.4.3).
const (
	FIDHidden    uint8 = 1  // Existence: need not be made known to the user
	FIDDirectory uint8 = 2  // Directory
	FIDDeleted   uint8 = 4  // Deleted
	FIDParent    uint8 = 8  // Parent: the ICB is the parent directory
	FIDMetadata  uint8 = 16 // Metadata: implementation use stream
)

// FID is a File Identifier Descriptor (ECMA-167 4/14.4; UDF 2.50 2.3.4).
type FID struct {
	Tag             Tag
	Version         uint16 // File Version Number (4/14.4.2)
	Characteristics uint8  // File Characteristics (4/14.4.3)
	ICB             LongAD // ICB (4/14.4.5)
	ImplUse         []byte // Implementation Use, L_IU bytes (4/14.4.7), a copy
	Identifier      []byte // File Identifier, L_FI bytes, OSTA CS0 (4/14.4.8), a copy
	Size            int    // descriptor length including padding (4/14.4.9)
}

// fidHeader is the byte position of the Implementation Use field of a FID
// (ECMA-167 figure 4/12).
const fidHeader = 38

// ParseFID decodes the File Identifier Descriptor at b[0]; len(b) is the
// number of directory bytes that remain, and loc is the logical block that
// holds b[0]. Size is 38 + L_IU + L_FI rounded up to a multiple of 4
// (ECMA-167 4/14.4.9) and must not exceed len(b); the tag is verified by
// Check over those Size bytes. A FID with the Parent bit must have L_FI 0
// (4/14.4.4) and the Directory bit (4/14.4.3).
func ParseFID(b []byte, loc uint32) (FID, error) {
	if len(b) < fidHeader {
		return FID{}, udferr.Corrupt("File Identifier Descriptor", "ECMA-167 4/14.4",
			strconv.Itoa(len(b))+" bytes left, a FID needs at least 38")
	}
	lenFI, lenIU := int(b[19]), int(le.Uint16(b[36:]))
	n := fidHeader + lenIU + lenFI
	size := (n + 3) &^ 3 // 4/14.4.9
	if size > len(b) {
		return FID{}, udferr.Corrupt("File Identifier Descriptor", "ECMA-167 4/14.4.9",
			"FID of "+strconv.Itoa(size)+" bytes exceeds the "+strconv.Itoa(len(b))+" bytes left")
	}
	b = b[:size]
	t, err := Check(b, TagFID, loc)
	if err != nil {
		return FID{}, err
	}
	f := FID{
		Tag:             t,
		Version:         le.Uint16(b[16:]),
		Characteristics: b[18],
		ICB:             ParseLongAD(b[20:]),
		ImplUse:         append([]byte{}, b[fidHeader:fidHeader+lenIU]...),
		Identifier:      append([]byte{}, b[fidHeader+lenIU:n]...),
		Size:            size,
	}
	if f.Characteristics&FIDParent != 0 {
		if f.Characteristics&FIDDirectory == 0 {
			return FID{}, udferr.Corrupt("File Identifier Descriptor", "ECMA-167 4/14.4.3",
				"parent bit set without the directory bit")
		}
		if lenFI != 0 {
			return FID{}, udferr.Corrupt("File Identifier Descriptor", "ECMA-167 4/14.4.4",
				"parent FID with file identifier length "+strconv.Itoa(lenFI))
		}
	}
	return f, nil
}

// PathComponent is a Path Component (ECMA-167 4/14.16.1; UDF 2.50 2.3.12).
type PathComponent struct {
	Type       uint8  // Component Type (4/14.16.1.1)
	Identifier []byte // Component Identifier, L_CI bytes, OSTA CS0 (4/14.16.1.4), a copy
	Version    uint16 // Component File Version Number (4/14.16.1.3)
}

// ParsePathname decodes a pathname: the Path Components recorded one after
// the other in b (ECMA-167 4/14.16). A component must fit in b (4/14.16.1),
// have a type from 1 to 5 (4/14.16.1.1), and an L_CI that is 0 for types 2
// to 4 and greater than 0 for type 5 (4/14.16.1.2).
func ParsePathname(b []byte) ([]PathComponent, error) {
	var pcs []PathComponent
	for off := 0; off < len(b); {
		if len(b)-off < pathComponentHeader {
			return nil, udferr.Corrupt("Path Component", "ECMA-167 4/14.16.1",
				strconv.Itoa(len(b)-off)+" bytes left at byte "+strconv.Itoa(off)+", a component needs 4")
		}
		typ, lenCI := b[off], int(b[off+1])
		end := off + pathComponentHeader + lenCI
		if end > len(b) {
			return nil, udferr.Corrupt("Path Component", "ECMA-167 4/14.16.1",
				"component identifier of "+strconv.Itoa(lenCI)+" bytes at byte "+strconv.Itoa(off)+
					" runs past the "+strconv.Itoa(len(b))+" bytes of the pathname")
		}
		switch typ {
		case 1:
		case 2, 3, 4:
			if lenCI != 0 {
				return nil, udferr.Corrupt("Path Component", "ECMA-167 4/14.16.1.2",
					"component type "+strconv.Itoa(int(typ))+" with identifier length "+strconv.Itoa(lenCI))
			}
		case 5:
			if lenCI == 0 {
				return nil, udferr.Corrupt("Path Component", "ECMA-167 4/14.16.1.2",
					"component type 5 with identifier length 0")
			}
		default:
			return nil, udferr.Corrupt("Path Component", "ECMA-167 4/14.16.1.1",
				"reserved component type "+strconv.Itoa(int(typ)))
		}
		pcs = append(pcs, PathComponent{
			Type:       typ,
			Identifier: append([]byte{}, b[off+pathComponentHeader:end]...),
			Version:    le.Uint16(b[off+2:]),
		})
		off = end
	}
	return pcs, nil
}

// pathComponentHeader is the byte position of the Component Identifier
// (ECMA-167 figure 4/46).
const pathComponentHeader = 4
