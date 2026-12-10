package desc

// VSD is a Volume Structure Descriptor (ECMA-167 2/9.1).
type VSD struct {
	Type    uint8  // Structure Type (2/9.1.1)
	ID      string // Standard Identifier (2/9.1.2)
	Version uint8  // Structure Version (2/9.1.3)
}

// ParseVSD decodes the Volume Structure Descriptor at b[0]. ok is true only
// if b holds at least the 7 bytes of the type, identifier and version, and
// the Standard Identifier is one of those of ECMA-167 2/9.1.2: BEA01, BOOT2,
// CD001, CDW02, NSR02, NSR03, TEA01.
func ParseVSD(b []byte) (VSD, bool) {
	if len(b) < 7 {
		return VSD{}, false
	}
	id := string(b[1:6])
	switch id {
	case "BEA01", "BOOT2", "CD001", "CDW02", "NSR02", "NSR03", "TEA01":
		return VSD{Type: b[0], ID: id, Version: b[6]}, true
	default:
		return VSD{}, false
	}
}
