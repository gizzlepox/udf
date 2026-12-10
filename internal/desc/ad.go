package desc

import (
	"strconv"

	"github.com/gizzlepox/udf/internal/udferr"
)

// ExtentType is the type of an extent: the two most significant bits of an
// Extent Length (ECMA-167 4/14.14.1.1).
type ExtentType uint8

// Extent types (ECMA-167 4/14.14.1.1, figure 4/42).
const (
	Recorded             ExtentType = 0 // recorded and allocated
	AllocatedNotRecorded ExtentType = 1 // not recorded but allocated
	NotAllocated         ExtentType = 2 // not recorded and not allocated
	NextExtent           ExtentType = 3 // next extent of allocation descriptors (4/12)
)

// Allocation descriptor forms: ICB Tag Flags bits 0 to 2 (ECMA-167 4/14.6.8).
const (
	FormShort    = 0 // short_ad (4/14.14.1)
	FormLong     = 1 // long_ad (4/14.14.2)
	FormExt      = 2 // ext_ad (4/14.14.3)
	FormEmbedded = 3 // data recorded in the Allocation Descriptors field
)

// ShortAD is a short_ad (ECMA-167 4/14.14.1; UDF 2.50 2.3.10).
type ShortAD struct {
	Length   uint32     // 30-bit Extent Length in bytes (4/14.14.1.1)
	Type     ExtentType // two most significant bits of Extent Length
	Position uint32     // Extent Position, a logical block number (4/14.14.1.2)
}

// LongAD is a long_ad (ECMA-167 4/14.14.2; UDF 2.50 2.3.10.1).
type LongAD struct {
	Length   uint32     // 30-bit Extent Length in bytes (4/14.14.2.1)
	Type     ExtentType // two most significant bits of Extent Length
	Location LBAddr     // Extent Location (4/14.14.2.2)
	ImplUse  [6]byte    // Implementation Use, ADImpUse in UDF (4/14.14.2.3)
}

// ExtAD is an ext_ad (ECMA-167 4/14.14.3).
type ExtAD struct {
	Length   uint32     // 30-bit Extent Length in bytes (4/14.14.3.1)
	Type     ExtentType // two most significant bits of Extent Length
	Recorded uint32     // 30-bit Recorded Length (4/14.14.3.2)
	Info     uint32     // Information Length (4/14.14.3.3)
	Location LBAddr     // Extent Location (4/14.14.3.4)
}

// Sizes of the allocation descriptors (ECMA-167 figures 4/41, 4/43, 4/44).
const (
	shortADSize = 8
	longADSize  = 16
	extADSize   = 20
)

// ParseShortAD decodes the 8-byte short_ad at b[0]. b must hold at least 8
// bytes.
func ParseShortAD(b []byte) ShortAD {
	n, typ := extentLength(b)
	return ShortAD{Length: n, Type: typ, Position: le.Uint32(b[4:])}
}

// lengthMask selects the 30-bit length of an Extent Length or Recorded
// Length (ECMA-167 4/14.14.1.1, 4/14.14.3.2).
const lengthMask = 1<<30 - 1

// extentLength splits the Extent Length at b[0] into its 30-bit length and
// its 2-bit type (ECMA-167 4/14.14.1.1).
func extentLength(b []byte) (uint32, ExtentType) {
	v := le.Uint32(b)
	return v & lengthMask, ExtentType(v >> 30)
}

// ParseLongAD decodes the 16-byte long_ad at b[0]. b must hold at least 16
// bytes.
func ParseLongAD(b []byte) LongAD {
	n, typ := extentLength(b)
	a := LongAD{Length: n, Type: typ, Location: ParseLBAddr(b[4:])}
	copy(a.ImplUse[:], b[10:])
	return a
}

// ParseExtAD decodes the 20-byte ext_ad at b[0]. b must hold at least 20
// bytes.
func ParseExtAD(b []byte) ExtAD {
	n, typ := extentLength(b)
	return ExtAD{
		Length:   n,
		Type:     typ,
		Recorded: le.Uint32(b[4:]) & lengthMask, // the two reserved bits are ignored
		Info:     le.Uint32(b[8:]),
		Location: ParseLBAddr(b[12:]),
	}
}

// AD is the form-independent view of an allocation descriptor used by the
// ICB layer. For a short_ad HasPartition is false: the extent is in the
// partition the descriptor is recorded in (4/14.14.1.2). Recorded is the
// number of bytes recorded from the start of the extent: Recorded Length for
// an ext_ad (4/14.14.3.2), Length for the other forms.
type AD struct {
	Type         ExtentType
	Length       uint32
	Block        uint32
	Partition    uint16
	HasPartition bool
	Recorded     uint32
}

// ParseADs decodes a sequence of allocation descriptors of one form
// (FormShort, FormLong or FormExt) recorded in b (ECMA-167 4/12, 4/14.14).
// The sequence ends at the end of b, at a descriptor whose 30-bit Extent
// Length is 0 (not returned; done is true), or after a descriptor of type
// NextExtent (returned last; done is false). Errors: a descriptor that does
// not fit in b (4/14.14), a zero length with a non-zero type (4/14.14.1.1),
// an ext_ad whose Recorded Length or Information Length exceeds its Extent
// Length (4/14.14.3), another form (4/14.6.8).
func ParseADs(b []byte, form int) (ads []AD, done bool, err error) {
	var size int
	switch form {
	case FormShort:
		size = shortADSize
	case FormLong:
		size = longADSize
	case FormExt:
		size = extADSize
	default:
		return nil, false, udferr.Corrupt("allocation descriptors", "ECMA-167 4/14.6.8",
			"allocation descriptor form "+strconv.Itoa(form)+" is not short_ad, long_ad or ext_ad")
	}
	for off := 0; off < len(b); off += size {
		if len(b)-off < size {
			return nil, false, udferr.Corrupt("allocation descriptors", "ECMA-167 4/14.14",
				strconv.Itoa(len(b)-off)+" bytes left at byte "+strconv.Itoa(off)+
					", a descriptor needs "+strconv.Itoa(size))
		}
		var ad AD
		var info uint32 // ext_ad Information Length
		switch form {
		case FormShort:
			s := ParseShortAD(b[off : off+shortADSize])
			ad = AD{Type: s.Type, Length: s.Length, Block: s.Position, Recorded: s.Length}
		case FormLong:
			l := ParseLongAD(b[off : off+longADSize])
			ad = AD{
				Type: l.Type, Length: l.Length, Block: l.Location.Block,
				Partition: l.Location.Partition, HasPartition: true, Recorded: l.Length,
			}
		default: // FormExt
			e := ParseExtAD(b[off : off+extADSize])
			info = e.Info
			ad = AD{
				Type: e.Type, Length: e.Length, Block: e.Location.Block,
				Partition: e.Location.Partition, HasPartition: true, Recorded: e.Recorded,
			}
		}
		if ad.Length == 0 {
			if ad.Type != Recorded {
				return nil, false, udferr.Corrupt("allocation descriptors", "ECMA-167 4/14.14.1.1",
					"descriptor at byte "+strconv.Itoa(off)+" has length 0 and type "+strconv.Itoa(int(ad.Type)))
			}
			return ads, true, nil
		}
		if form == FormExt && (ad.Recorded > ad.Length || info > ad.Length) {
			return nil, false, udferr.Corrupt("allocation descriptors", "ECMA-167 4/14.14.3",
				"ext_ad at byte "+strconv.Itoa(off)+": recorded length "+
					strconv.FormatUint(uint64(ad.Recorded), 10)+" or information length "+
					strconv.FormatUint(uint64(info), 10)+" exceeds extent length "+
					strconv.FormatUint(uint64(ad.Length), 10))
		}
		ads = append(ads, ad)
		if ad.Type == NextExtent {
			return ads, false, nil
		}
	}
	return ads, false, nil
}
