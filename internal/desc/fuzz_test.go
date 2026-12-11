package desc

import (
	"bytes"
	"slices"
	"sync"
	"testing"

	"github.com/gizzlepox/udf/internal/crc"
	"github.com/gizzlepox/udf/internal/udftest"
)

// fuzzSeal makes the tag at b[0] pass the checksum and CRC of Check, so that
// mutations reach the descriptor body: it sets the Tag Identifier to id, a
// Descriptor Version other than 2 or 3 to 3, cuts the Descriptor CRC Length
// to the bytes available, and recomputes the CRC and the checksum. It
// returns the Tag Location to verify against. b shorter than a tag is left
// as it is.
func fuzzSeal(b []byte, id uint16) uint32 {
	if len(b) < tagSize {
		return 0
	}
	le.PutUint16(b[0:], id)
	if v := le.Uint16(b[2:]); v != 2 && v != 3 {
		le.PutUint16(b[2:], 3)
	}
	n := min(int(le.Uint16(b[10:])), len(b)-tagSize)
	le.PutUint16(b[10:], uint16(n))
	le.PutUint16(b[8:], crc.Checksum(b[tagSize:tagSize+n]))
	b[4] = tagChecksum(b)
	return le.Uint32(b[12:])
}

// fuzzImage is a built metadata volume whose descriptors seed the targets.
var fuzzImage = sync.OnceValues(func() (*udftest.Image, *udftest.Layout) {
	data := bytes.Repeat([]byte("descriptor seed "), 300)
	im, lay, err := udftest.Build(udftest.Spec{Metadata: true, Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "a", Data: data, ExtentBytes: 2048, AEDEvery: 1},
		udftest.File{Name: "b", Data: []byte("b"), Strategy4096: 1, Extended: true},
		udftest.File{Name: "c", Data: data, Form: FormExt},
		udftest.Symlink{Name: "l", Components: []udftest.PathComponent{{Type: 2}, {Type: 5, Name: "a"}, {Type: 3}}},
		udftest.Dir{Name: "d", NameID: 16, Children: []udftest.Node{udftest.File{Name: "\U0001F600"}}},
	}}})
	if err != nil {
		panic(err)
	}
	return im, lay
})

// seedSectors returns the sectors of the built image that hold descriptors.
func seedSectors() [][]byte {
	im, lay := fuzzImage()
	sectors := []uint64{
		lay.MainVDS.PVD, lay.MainVDS.IUVD, lay.MainVDS.PD, lay.MainVDS.LVD, lay.MainVDS.USD, lay.MainVDS.TD,
		lay.LVID, 16, 17, 18,
	}
	sectors = append(sectors, lay.Anchors...)
	root := lay.Entries["."]
	sectors = append(sectors, lay.PartitionSector(root.Partition, lay.FSDBlock))
	for _, path := range []string{".", "a", "b", "c", "l", "d"} {
		e := lay.Entries[path]
		sectors = append(sectors, e.Sector)
		sectors = append(sectors, e.DataSectors...)
		sectors = append(sectors, e.AEDSectors...)
		for _, s := range e.Chain {
			sectors = append(sectors, s, s+1)
		}
	}
	out := make([][]byte, 0, len(sectors))
	for _, s := range sectors {
		out = append(out, im.Sector(s))
	}
	return out
}

func FuzzCheck(f *testing.F) {
	for _, s := range seedSectors() {
		f.Add(s, le.Uint16(s), le.Uint32(s[12:]))
	}
	f.Add([]byte{}, TagFE, uint32(0))
	f.Fuzz(func(t *testing.T, data []byte, id uint16, loc uint32) {
		_, _ = ParseTag(data)
		tag, err := Check(data, id, loc)
		if err != nil {
			return
		}
		if tag.ID != id || tag.Location != loc || tag.Version != 2 && tag.Version != 3 ||
			tagSize+int(tag.CRCLength) > len(data) {
			t.Fatalf("Check accepted %+v for id %d, location %d, %d bytes", tag, id, loc, len(data))
		}
	})
}

// FuzzParseDescriptors runs the other decoders of the package on the input,
// sealed with the tag identifier of each.
func FuzzParseDescriptors(f *testing.F) {
	for _, s := range seedSectors() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		b := slices.Clone(data)
		padded := append(slices.Clone(b), make([]byte, 64)...)
		_, _ = ParseVSD(b)
		_ = ParseICBTag(padded).Form()
		id := ParseEntityID(padded)
		_, _, _ = id.String(), id.UDFRevision(), id.DomainFlags()
		_ = ParseCharspec(padded).IsOSTACS0()
		_, _ = ParsePathname(b)
		_, _ = ParseAVDP(b, fuzzSeal(b, TagAVDP))
		_, _ = ParseVDP(b, fuzzSeal(b, TagVDP))
		_, _ = ParsePVD(b, fuzzSeal(b, TagPVD))
		_, _ = ParsePD(b, fuzzSeal(b, TagPD))
		_, _ = ParseTD(b, fuzzSeal(b, TagTD))
		_, _ = ParseFSD(b, fuzzSeal(b, TagFSD))
		_, _ = ParseIE(b, fuzzSeal(b, TagIE))
		_, _ = ParseTE(b, fuzzSeal(b, TagTE))
		if lvid, err := ParseLVID(b, fuzzSeal(b, TagLVID)); err == nil {
			if len(lvid.FreeSpace) != int(lvid.NumPartitions) || len(lvid.Size) != int(lvid.NumPartitions) ||
				lvidHeader+8*uint64(lvid.NumPartitions)+uint64(lvid.ImplUseLength) > uint64(len(b)) {
				t.Fatalf("LVID of %d partitions, L_IU %d accepted from %d bytes", lvid.NumPartitions, lvid.ImplUseLength, len(b))
			}
		}
		if aed, err := ParseAED(b, fuzzSeal(b, TagAED)); err == nil {
			if len(aed.AD) != int(aed.LenAD) || aedHeader+len(aed.AD) > len(b) {
				t.Fatalf("AED L_AD %d accepted from %d bytes", aed.LenAD, len(b))
			}
		}
	})
}

func FuzzParseEntry(f *testing.F) {
	for _, s := range seedSectors() {
		f.Add(s, le.Uint16(s) == TagEFE)
	}
	f.Add(feBytes(0, 8, shortADBytes(Recorded, 2048, 4)), false)
	f.Add(efeBytes(0, 0, longADBytes(Recorded, 2048, 4, 1)), true)
	f.Fuzz(func(t *testing.T, data []byte, extended bool) {
		b := slices.Clone(data)
		id, header := TagFE, feHeader
		if extended {
			id, header = TagEFE, efeHeader
		}
		e, err := ParseEntry(b, fuzzSeal(b, id))
		if err != nil {
			return
		}
		end := uint64(header) + uint64(e.LenEA) + uint64(e.LenAD)
		if e.Extended != extended || end > uint64(len(b)) || len(e.AD) != int(e.LenAD) ||
			!bytes.Equal(e.AD, b[header+int(e.LenEA):end]) {
			t.Fatalf("entry L_EA %d, L_AD %d, %d AD bytes accepted from %d bytes", e.LenEA, e.LenAD, len(e.AD), len(b))
		}
		_, _ = e.Modification.Time()
		if form := e.ICB.Form(); form < FormEmbedded {
			checkADs(t, e.AD, form)
		}
	})
}

func FuzzParseFID(f *testing.F) {
	for _, s := range seedSectors() {
		f.Add(s)
	}
	f.Add(fidBytes(0, FIDDirectory, []byte{16, 0, 'a'}, nil, -1, 4))
	f.Add(fidBytes(0, FIDParent|FIDDirectory, nil, nil, -1, 0))
	f.Fuzz(func(t *testing.T, data []byte) {
		// Parse the input as a FID sequence, the way directory data is read
		// (ECMA-167 4/8.6); each FID is sealed before it is parsed.
		b := slices.Clone(data)
		for off := 0; off < len(b); {
			rest := b[off:]
			var loc uint32
			if len(rest) >= fidHeader {
				if size := (fidHeader + int(le.Uint16(rest[36:])) + int(rest[19]) + 3) &^ 3; size <= len(rest) {
					loc = fuzzSeal(rest[:size], TagFID)
				}
			}
			fid, err := ParseFID(rest, loc)
			if err != nil {
				return
			}
			if fid.Size < fidHeader || fid.Size%4 != 0 || fid.Size > len(rest) ||
				fidHeader+len(fid.ImplUse)+len(fid.Identifier) > fid.Size {
				t.Fatalf("FID of size %d, L_IU %d, L_FI %d accepted from %d bytes",
					fid.Size, len(fid.ImplUse), len(fid.Identifier), len(rest))
			}
			off += fid.Size
		}
	})
}

func FuzzParseLVD(f *testing.F) {
	im, lay := fuzzImage()
	f.Add(im.Sector(lay.MainVDS.LVD))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		b := slices.Clone(data)
		lvd, err := ParseLVD(b, fuzzSeal(b, TagLVD))
		if err != nil {
			return
		}
		if uint64(lvdHeader)+uint64(lvd.MapTableLength) > uint64(len(b)) || len(lvd.Maps) != int(lvd.NumMaps) {
			t.Fatalf("LVD map table length %d, %d of %d maps accepted from %d bytes",
				lvd.MapTableLength, len(lvd.Maps), lvd.NumMaps, len(b))
		}
		total := 0
		for _, m := range lvd.Maps {
			if m.Length < 2 {
				t.Fatalf("partition map of length %d accepted", m.Length)
			}
			total += int(m.Length)
		}
		if total > int(lvd.MapTableLength) {
			t.Fatalf("partition maps of %d bytes exceed the map table length %d", total, lvd.MapTableLength)
		}
	})
}

// checkADs parses b as allocation descriptors of the given form and fails
// on a result that breaks the rules of ParseADs.
func checkADs(t *testing.T, b []byte, form int) {
	t.Helper()
	ads, done, err := ParseADs(b, form)
	if err != nil {
		return
	}
	size := [...]int{shortADSize, longADSize, extADSize}[form]
	if len(ads)*size > len(b) {
		t.Fatalf("%d descriptors of form %d accepted from %d bytes", len(ads), form, len(b))
	}
	for i, ad := range ads {
		if ad.Length == 0 || ad.Recorded > ad.Length || ad.Type == NextExtent && (i != len(ads)-1 || done) ||
			(ad.Type == AllocatedNotRecorded || ad.Type == NotAllocated) && ad.Recorded != 0 {
			t.Fatalf("descriptor %d of %d accepted: %+v, done %t", i, len(ads), ad, done)
		}
	}
}

func FuzzParseADs(f *testing.F) {
	f.Add(uint8(FormShort), cat(shortADBytes(Recorded, 2048, 1), shortADBytes(NotAllocated, 4096, 0)))
	f.Add(uint8(FormLong), cat(longADBytes(Recorded, 2048, 1, 0), longADBytes(NextExtent, 2048, 9, 0)))
	f.Add(uint8(FormExt), cat(extADBytes(AllocatedNotRecorded, 4096, 0, 4096, 2, 1), make([]byte, 20)))
	f.Add(uint8(FormShort), []byte{})
	f.Add(uint8(FormEmbedded), []byte{0xff})
	f.Fuzz(func(t *testing.T, form uint8, data []byte) {
		if form > FormExt {
			if _, _, err := ParseADs(data, int(form)); err == nil {
				t.Fatalf("form %d accepted", form)
			}
			return
		}
		checkADs(t, data, int(form))
	})
}

func FuzzTimestamp(f *testing.F) {
	f.Add(timestampBytes(1, 60, 2026, 12, 11, 13, 14, 15, 16, 17, 18))
	f.Add(timestampBytes(1, -2047, 1980, 1, 1, 0, 0, 0, 0, 0, 0))
	f.Add(timestampBytes(1, 0, -32768, 255, 255, 255, 255, 255, 255, 255, 255))
	f.Fuzz(func(_ *testing.T, data []byte) {
		b := append(slices.Clone(data), make([]byte, 12)...)
		_, _ = ParseTimestamp(b).Time()
	})
}
