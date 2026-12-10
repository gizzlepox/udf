package udf

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udftest"
)

// buildImage builds a synthetic image or fails the test.
func buildImage(t *testing.T, s udftest.Spec) (*udftest.Image, *udftest.Layout) {
	t.Helper()
	im, lay, err := udftest.Build(s)
	if err != nil {
		t.Fatalf("udftest.Build: %v", err)
	}
	return im, lay
}

// testReader wraps ra in a reader of size bytes or fails the test.
func testReader(t *testing.T, ra io.ReaderAt, size int64) *reader {
	t.Helper()
	rd, err := newReader(ra, size)
	if err != nil {
		t.Fatal(err)
	}
	return rd
}

// openVolume runs readVolume on an image.
func openVolume(t *testing.T, ra io.ReaderAt, size int64) (*volume, error) {
	t.Helper()
	return readVolume(testReader(t, ra, size))
}

// wantCorrupt fails the test unless err is a *CorruptError that matches
// ErrCorrupt, and returns a copy of it.
func wantCorrupt(t *testing.T, err error) CorruptError {
	t.Helper()
	var ce *CorruptError
	if !errors.As(err, &ce) || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("error %v, want a *CorruptError", err)
	}
	return *ce
}

// wantUnsupported fails the test unless err is an *UnsupportedError for
// feature, and returns a copy of it.
func wantUnsupported(t *testing.T, err error, feature string) UnsupportedError {
	t.Helper()
	var ue *UnsupportedError
	if !errors.As(err, &ue) {
		t.Fatalf("error %v, want an *UnsupportedError", err)
	}
	if ue.Feature != feature {
		t.Errorf("Feature %q, want %q", ue.Feature, feature)
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("error %v does not match errors.ErrUnsupported", err)
	}
	return *ue
}

// putU16 and putU32 patch a little-endian field of sector n.
func putU16(im *udftest.Image, n uint64, off int, v uint16) {
	im.Patch(n, off, binary.LittleEndian.AppendUint16(nil, v))
}

func putU32(im *udftest.Image, n uint64, off int, v uint32) {
	im.Patch(n, off, binary.LittleEndian.AppendUint32(nil, v))
}

// extentAD encodes an extent_ad (ECMA-167 3/7.1).
func extentAD(length, loc uint32) []byte {
	b := binary.LittleEndian.AppendUint32(nil, length)
	return binary.LittleEndian.AppendUint32(b, loc)
}

// moveDescriptor copies the descriptor of sector from to sector to and
// makes its Tag Location the new sector (ECMA-167 3/7.2.8).
func moveDescriptor(im *udftest.Image, from, to uint64) {
	im.SetSector(to, im.Sector(from))
	putU32(im, to, 12, uint32(to))
	im.Retag(to, 0)
}

// vdSector encodes a 512-byte volume descriptor with tag id at sector loc;
// fill sets the fields after the tag.
func vdSector(id uint16, loc uint64, fill func(b []byte)) []byte {
	b := make([]byte, udftest.SectorSize)
	if fill != nil {
		fill(b)
	}
	udftest.Tag(id, 3, uint32(loc), b, 512-16)
	return b
}

// damage flips a byte inside the descriptor body of sector n, so its CRC
// fails (ECMA-167 3/7.2.6).
func damage(im *udftest.Image, n uint64) {
	s := im.Sector(n)
	s[100] ^= 0xFF
	im.SetSector(n, s)
}

// patchedReaderAt overlays sectors on a reader.
type patchedReaderAt struct {
	ra      io.ReaderAt
	sectors map[uint64][]byte
}

func (p patchedReaderAt) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.ra.ReadAt(b, off)
	for s, data := range p.sectors {
		start := int64(s) * sectorSize
		lo, hi := max(start, off), min(start+sectorSize, off+int64(n))
		if lo < hi {
			copy(b[lo-off:hi-off], data[lo-start:])
		}
	}
	return n, err
}

// sectorOf reads sector n of ra.
func sectorOf(t *testing.T, ra io.ReaderAt, n uint64) []byte {
	t.Helper()
	b := make([]byte, sectorSize)
	if _, err := ra.ReadAt(b, int64(n)*sectorSize); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadVolume_Fixtures(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			s, ok := survey[name]
			if !ok {
				t.Fatalf("no survey entry for %s", name)
			}
			im := openFixture(t, name)
			if im.Size != s.bytes {
				t.Errorf("fixture size %d, survey %d", im.Size, s.bytes)
			}
			v, err := openVolume(t, im, im.Size)
			if err != nil {
				t.Fatal(err)
			}
			if v.revision != s.revision {
				t.Errorf("revision %#04x, want %#04x", v.revision, s.revision)
			}
			if v.anchor != 256 || v.usedReserve {
				t.Errorf("anchor %d, usedReserve %v; want 256, false", v.anchor, v.usedReserve)
			}
			if id := v.pvd.VolumeID; id[0] != 8 || string(id[1:1+len(s.volumeID)]) != s.volumeID {
				t.Errorf("PVD Volume Identifier %q, want %q", id, s.volumeID)
			}
			if v.pvd.Tag.Location != s.mainVDS {
				t.Errorf("PVD at sector %d, want the first sector of the main VDS %d", v.pvd.Tag.Location, s.mainVDS)
			}
			wantMaps := 1
			if s.metadata {
				wantMaps = 2
			}
			if len(v.lvd.Maps) != wantMaps {
				t.Fatalf("%d partition maps, want %d", len(v.lvd.Maps), wantMaps)
			}
			if m := v.lvd.Maps[0]; m.Type != 1 || m.Number != 0 || m.VolSeq != 1 {
				t.Errorf("map 0: type %d partition %d volume %d, want Type 1 for partition 0 on volume 1", m.Type, m.Number, m.VolSeq)
			}
			if s.metadata {
				m := v.lvd.Maps[1]
				if m.Type != 2 || m.Metadata == nil || m.Number != 0 {
					t.Errorf("map 1: type %d %q partition %d, want a Metadata Partition Map for partition 0", m.Type, m.TypeID.String(), m.Number)
				}
			}
			pd, ok := v.pds[0]
			if !ok || len(v.pds) != 1 {
				t.Fatalf("partition descriptors %v, want one numbered 0", v.pds)
			}
			if pd.Start != s.partStart || pd.Length != s.partLength {
				t.Errorf("partition start %d length %d, want %d %d", pd.Start, pd.Length, s.partStart, s.partLength)
			}
			if v.lvid == nil || v.lvid.Impl == nil {
				t.Fatal("no LVID with implementation use")
			}
			if iu := v.lvid.Impl; iu.Files != s.files || iu.Dirs != s.dirs || iu.MinRead != s.revision {
				t.Errorf("LVID files %d dirs %d min read %#04x, want %d %d %#04x",
					iu.Files, iu.Dirs, iu.MinRead, s.files, s.dirs, s.revision)
			}
			// The survey's anchors verify (ECMA-167 3/8.4.2.1).
			n := uint64(im.Size/sectorSize - 1)
			anchors := []uint64{256, n}
			if s.anchorN256 {
				anchors = append(anchors, n-256)
			}
			for _, a := range anchors {
				if _, err := desc.ParseAVDP(sectorOf(t, im, a), uint32(a)); err != nil {
					t.Errorf("anchor at %d: %v", a, err)
				}
			}
		})
	}
}

func TestCheckVRS_Bridge(t *testing.T) {
	for _, name := range []string{"dvd102_apple", "dvd102_vso"} {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			if !survey[name].bridge {
				t.Fatal("survey lists no bridge")
			}
			if err := checkVRS(testReader(t, im, im.Size)); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("builder", func(t *testing.T) {
		im, _ := buildImage(t, udftest.Spec{Revision: 0x0102, Bridge: true})
		if err := checkVRS(testReader(t, im, im.Size())); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCheckVRS_NotUDF(t *testing.T) {
	vsd := func(id string) []byte {
		b := make([]byte, udftest.SectorSize)
		copy(b[1:6], id)
		b[6] = 1
		return b
	}
	zero := udftest.NewImage(512)

	noBEA, _ := buildImage(t, udftest.Spec{})
	noBEA.SetSector(16, nil)

	cd := udftest.NewImage(512)
	cd.SetSector(16, vsd("CD001"))
	cd.SetSector(17, vsd("CD001"))

	// An extended area without an NSR descriptor (ECMA-167 2/9.1, 3/9.1).
	noNSR := udftest.NewImage(512)
	noNSR.SetSector(16, vsd("BEA01"))
	noNSR.SetSector(17, vsd("TEA01"))

	// NSR03 outside an extended area.
	outside := udftest.NewImage(512)
	outside.SetSector(16, vsd("NSR03"))
	outside.SetSector(17, vsd("BEA01"))
	outside.SetSector(18, vsd("TEA01"))

	// The extended area is never closed by TEA01.
	open := udftest.NewImage(512)
	open.SetSector(16, vsd("BEA01"))
	open.SetSector(17, vsd("NSR03"))

	// The extended area lies beyond the 64 sector scan (design 9).
	far := udftest.NewImage(512)
	for n := uint64(16); n < 16+maxVRSSectors; n++ {
		far.SetSector(n, vsd("CD001"))
	}
	far.SetSector(16+maxVRSSectors, vsd("BEA01"))
	far.SetSector(17+maxVRSSectors, vsd("NSR03"))
	far.SetSector(18+maxVRSSectors, vsd("TEA01"))

	// The extended area ends in the 65th sector, one past the scan.
	edge := udftest.NewImage(512)
	for n := uint64(16); n < 16+maxVRSSectors-2; n++ {
		edge.SetSector(n, vsd("CD001"))
	}
	edge.SetSector(16+maxVRSSectors-2, vsd("BEA01"))
	edge.SetSector(16+maxVRSSectors-1, vsd("NSR03"))
	edge.SetSector(16+maxVRSSectors, vsd("TEA01"))

	// TEA01 closes an extended area without NSR; an NSR after it is
	// outside every extended area.
	reset := udftest.NewImage(512)
	reset.SetSector(16, vsd("BEA01"))
	reset.SetSector(17, vsd("TEA01"))
	reset.SetSector(18, vsd("NSR03"))
	reset.SetSector(19, vsd("TEA01"))

	tiny := udftest.NewImage(17)
	tiny.SetSector(16, vsd("BEA01"))

	for _, tt := range []struct {
		name string
		im   *udftest.Image
	}{
		{"all zero 1 MiB", zero},
		{"builder without BEA01", noBEA},
		{"CD001 only", cd},
		{"no NSR", noNSR},
		{"NSR outside the extended area", outside},
		{"no TEA01", open},
		{"beyond the scan limit", far},
		{"TEA01 one past the scan limit", edge},
		{"NSR after a closed extended area", reset},
		{"image ends in the VRS", tiny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := checkVRS(testReader(t, tt.im, tt.im.Size()))
			if !errors.Is(err, ErrNotUDF) {
				t.Fatalf("checkVRS = %v, want ErrNotUDF", err)
			}
			if _, err := openVolume(t, tt.im, tt.im.Size()); !errors.Is(err, ErrNotUDF) {
				t.Errorf("readVolume = %v, want ErrNotUDF", err)
			}
		})
	}
}

func TestCheckVRS_ScanLimit(t *testing.T) {
	// The extended area in the last three of the 64 sectors scanned.
	im := udftest.NewImage(512)
	for n := uint64(16); n < 16+maxVRSSectors-3; n++ {
		b := make([]byte, udftest.SectorSize)
		copy(b[1:], "CD001\x01")
		im.SetSector(n, b)
	}
	for i, id := range []string{"BEA01", "NSR03", "TEA01"} {
		b := make([]byte, udftest.SectorSize)
		copy(b[1:], id+"\x01")
		im.SetSector(16+maxVRSSectors-3+uint64(i), b)
	}
	if err := checkVRS(testReader(t, im, im.Size())); err != nil {
		t.Fatalf("checkVRS = %v", err)
	}
}

func TestFindAnchor_Fallbacks(t *testing.T) {
	all := udftest.Anchor256 | udftest.AnchorN256 | udftest.AnchorN
	tests := []struct {
		name    string
		anchors udftest.AnchorSet
		zero    []int // indexes into Layout.Anchors to zero
		want    int   // index of the anchor used, -1 for ErrNotUDF
	}{
		{"256 used first", all, nil, 0},
		{"256 zero, N used", udftest.Anchor256 | udftest.AnchorN, []int{0}, 1},
		{"256 zero, N minus 256 used", all, []int{0}, 1},
		{"256 and N zero, N minus 256 used", all, []int{0, 2}, 1},
		{"256 and N minus 256 zero, N used", all, []int{0, 1}, 2},
		{"none", udftest.Anchor256 | udftest.AnchorN, []int{0, 1}, -1},
		{"none of three", all, []int{0, 1, 2}, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{Anchors: tt.anchors})
			for _, i := range tt.zero {
				im.SetSector(lay.Anchors[i], nil)
			}
			rd := testReader(t, im, im.Size())
			avdp, at, err := findAnchor(rd)
			if tt.want < 0 {
				if !errors.Is(err, ErrNotUDF) {
					t.Fatalf("findAnchor = %v, want ErrNotUDF", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if at != lay.Anchors[tt.want] {
				t.Errorf("anchor at %d, want %d (anchors %v)", at, lay.Anchors[tt.want], lay.Anchors)
			}
			if uint64(avdp.Main.Location) != lay.MainVDS.PVD {
				t.Errorf("main VDS at %d, want %d", avdp.Main.Location, lay.MainVDS.PVD)
			}
			v, err := readVolume(rd)
			if err != nil {
				t.Fatal(err)
			}
			if v.anchor != at {
				t.Errorf("volume anchor %d, want %d", v.anchor, at)
			}
		})
	}

	t.Run("image smaller than 256 sectors", func(t *testing.T) {
		im := udftest.NewImage(100)
		if _, _, err := findAnchor(testReader(t, im, im.Size())); !errors.Is(err, ErrNotUDF) {
			t.Fatalf("findAnchor = %v, want ErrNotUDF", err)
		}
	})
	t.Run("empty image", func(t *testing.T) {
		im := udftest.NewImage(0)
		if _, _, err := findAnchor(testReader(t, im, im.Size())); !errors.Is(err, ErrNotUDF) {
			t.Fatalf("findAnchor = %v, want ErrNotUDF", err)
		}
	})
}

func TestFindAnchor_BadTag(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{})
	// The anchor at 256 records Tag Location 257: checksum and CRC are
	// valid, the location is not (ECMA-167 3/7.2.8).
	putU32(im, 256, 12, 257)
	im.Retag(256, 0)
	avdp, at, err := findAnchor(testReader(t, im, im.Size()))
	if err != nil {
		t.Fatal(err)
	}
	if want := lay.Anchors[len(lay.Anchors)-1]; at != want {
		t.Errorf("anchor at %d, want %d", at, want)
	}
	if uint64(avdp.Tag.Location) != at {
		t.Errorf("anchor tag location %d at sector %d", avdp.Tag.Location, at)
	}

	// A Terminating Descriptor at 256 is no anchor (tag identifier 8).
	im.SetSector(256, vdSector(desc.TagTD, 256, nil))
	if _, at, err := findAnchor(testReader(t, im, im.Size())); err != nil || at == 256 {
		t.Errorf("findAnchor = %d, %v; want the anchor at N", at, err)
	}
}

func TestReadVDS_ReserveFallback(t *testing.T) {
	for _, tt := range []struct {
		name string
		spec udftest.Spec
	}{
		{"DVD layout", udftest.Spec{Revision: 0x0102}},
		{"BD layout, reserve after the partition", udftest.Spec{Metadata: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, tt.spec)
			damage(im, lay.MainVDS.LVD)
			v, err := openVolume(t, im, im.Size())
			if err != nil {
				t.Fatal(err)
			}
			if !v.usedReserve {
				t.Error("usedReserve is false")
			}
			if uint64(v.lvd.Tag.Location) != lay.ReserveVDS.LVD {
				t.Errorf("LVD from sector %d, want the reserve's %d", v.lvd.Tag.Location, lay.ReserveVDS.LVD)
			}
		})
	}

	// Real layouts: the main LVD damaged in an overlay of each fixture.
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			lvd := uint64(survey[name].mainVDS) + 3 // PVD, IUVD, PD, LVD on every surveyed disc
			s := sectorOf(t, im, lvd)
			if binary.LittleEndian.Uint16(s) != desc.TagLVD {
				t.Fatalf("sector %d holds tag %d, not an LVD", lvd, binary.LittleEndian.Uint16(s))
			}
			s[100] ^= 0xFF
			p := patchedReaderAt{im, map[uint64][]byte{lvd: s}}
			v, err := openVolume(t, p, im.Size)
			if err != nil {
				t.Fatal(err)
			}
			if !v.usedReserve {
				t.Error("usedReserve is false")
			}
			if v.revision != survey[name].revision || v.pds[0].Start != survey[name].partStart {
				t.Errorf("reserve gives revision %#04x partition start %d", v.revision, v.pds[0].Start)
			}
		})
	}

	t.Run("main sequence beyond the image end", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		for _, a := range lay.Anchors {
			im.Patch(a, 16, extentAD(16*sectorSize, uint32(im.Size()/sectorSize+10)))
			im.Retag(a, 0)
		}
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if !v.usedReserve {
			t.Error("usedReserve is false")
		}
	})

	t.Run("missing PVD in the main sequence", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		im.SetSector(lay.MainVDS.PVD, vdSector(desc.TagIUVD, lay.MainVDS.PVD, nil))
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if !v.usedReserve {
			t.Error("usedReserve is false")
		}
	})
}

func TestReadVDS_BothDamaged(t *testing.T) {
	for _, tt := range []struct {
		name string
		spec udftest.Spec
	}{
		{"reserve", udftest.Spec{}},
		{"no reserve", udftest.Spec{ReserveVDS: udftest.ReserveNone}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, tt.spec)
			damage(im, lay.MainVDS.LVD)
			if lay.ReserveVDS.LVD != 0 {
				damage(im, lay.ReserveVDS.LVD)
			}
			_, err := openVolume(t, im, im.Size())
			ce := wantCorrupt(t, err)
			if ce.Section != "ECMA-167 3/7.2.6" && ce.Section != "ECMA-167 3/8.4.2.2" {
				t.Errorf("Section %q", ce.Section)
			}
		})
	}
}

func TestReadVDS_Prevailing(t *testing.T) {
	// Two Partition Descriptors numbered 0 with VDSN 3 and 5 (ECMA-167
	// 3/8.4.3): the one with 5 prevails in either order. They differ in
	// Access Type.
	for _, tt := range []struct {
		name          string
		first, second uint32 // VDSN of the PD at its place and of the copy after it
	}{
		{"higher second", 3, 5},
		{"higher first", 5, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{})
			m := lay.MainVDS
			moveDescriptor(im, m.TD, m.TD+1)
			moveDescriptor(im, m.PD, m.TD)
			putU32(im, m.PD, 16, tt.first)
			putU32(im, m.PD, 184, tt.first)
			im.Retag(m.PD, 0)
			putU32(im, m.TD, 16, tt.second)
			putU32(im, m.TD, 184, tt.second)
			im.Retag(m.TD, 0)

			rd := testReader(t, im, im.Size())
			res, err := readVDS(rd, desc.ExtentAD{Length: 16 * sectorSize, Location: uint32(m.PVD)})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.pds) != 2 || res.count != 7 {
				t.Errorf("%d PDs, %d descriptors; want 2, 7", len(res.pds), res.count)
			}
			_, _, pds, err := prevailing(res)
			if err != nil {
				t.Fatal(err)
			}
			if pd := pds[0]; pd.VDSN != 5 || pd.AccessType != 5 {
				t.Errorf("prevailing PD has VDSN %d access type %d, want 5", pd.VDSN, pd.AccessType)
			}
			v, err := readVolume(rd)
			if err != nil {
				t.Fatal(err)
			}
			if v.pds[0].VDSN != 5 || v.usedReserve {
				t.Errorf("volume PD VDSN %d, usedReserve %v", v.pds[0].VDSN, v.usedReserve)
			}
		})
	}

	t.Run("classes", func(t *testing.T) {
		id := func(s string) (b [32]byte) {
			copy(b[:], s)
			return b
		}
		lvid := func(s string) (b [128]byte) {
			copy(b[:], s)
			return b
		}
		res := &vdsResult{
			pvds: []desc.PVD{
				{VDSN: 4, VolumeID: id("A"), Number: 1},
				{VDSN: 9, VolumeID: id("A"), Number: 2},
				{VDSN: 2, VolumeID: id("A"), Number: 3},
			},
			lvds: []desc.LVD{
				{VDSN: 1, LogicalVolumeID: lvid("L"), BlockSize: 1},
				{VDSN: 7, LogicalVolumeID: lvid("L"), BlockSize: 2},
			},
			pds: []desc.PD{
				{VDSN: 1, Number: 0, Start: 10},
				{VDSN: 6, Number: 1, Start: 20},
				{VDSN: 8, Number: 0, Start: 30},
				{VDSN: 2, Number: 1, Start: 40},
			},
		}
		pvd, lvd, pds, err := prevailing(res)
		if err != nil {
			t.Fatal(err)
		}
		if pvd.Number != 2 || lvd.BlockSize != 2 || len(pds) != 2 || pds[0].Start != 30 || pds[1].Start != 20 {
			t.Errorf("prevailing PVD %d LVD %d PDs %v", pvd.Number, lvd.BlockSize, pds)
		}

		res.pvds = append(res.pvds, desc.PVD{VDSN: 1, VolumeID: id("B")})
		_, _, _, err = prevailing(res)
		wantUnsupported(t, err, "multiple volume identities")

		res.pvds = res.pvds[:3]
		res.lvds = append(res.lvds, desc.LVD{VDSN: 1, LogicalVolumeID: lvid("M")})
		_, _, _, err = prevailing(res)
		wantUnsupported(t, err, "multiple logical volumes")

		_, _, _, err = prevailing(&vdsResult{lvds: res.lvds[:1]})
		wantCorrupt(t, err)
		_, _, _, err = prevailing(&vdsResult{pvds: res.pvds[:1]})
		wantCorrupt(t, err)
	})
}

func TestReadVDS_VDPChain(t *testing.T) {
	// The main VDS continues through a Volume Descriptor Pointer at the PD's
	// place to an extent at sector 200 (ECMA-167 3/10.3).
	im, lay := buildImage(t, udftest.Spec{})
	m := lay.MainVDS
	const next = 200
	moveDescriptor(im, m.PD, next)
	moveDescriptor(im, m.LVD, next+1)
	moveDescriptor(im, m.USD, next+2)
	moveDescriptor(im, m.TD, next+3)
	im.SetSector(m.PD, vdSector(desc.TagVDP, m.PD, func(b []byte) {
		binary.LittleEndian.PutUint32(b[16:], 9)
		copy(b[20:], extentAD(16*sectorSize, next))
	}))
	// The old LVD after the pointer is not part of the sequence.
	damage(im, m.LVD)

	rd := testReader(t, im, im.Size())
	res, err := readVDS(rd, desc.ExtentAD{Length: 16 * sectorSize, Location: uint32(m.PVD)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.pvds) != 1 || len(res.pds) != 1 || len(res.lvds) != 1 || res.count != 7 {
		t.Errorf("%d PVDs, %d PDs, %d LVDs, %d descriptors; want 1, 1, 1, 7", len(res.pvds), len(res.pds), len(res.lvds), res.count)
	}
	v, err := readVolume(rd)
	if err != nil {
		t.Fatal(err)
	}
	if v.usedReserve || v.lvd.Tag.Location != next+1 {
		t.Errorf("usedReserve %v, LVD at %d; want false, %d", v.usedReserve, v.lvd.Tag.Location, next+1)
	}

	t.Run("pointer with length 0 ends the sequence", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		m := lay.MainVDS
		im.SetSector(m.USD, vdSector(desc.TagVDP, m.USD, func(b []byte) {
			copy(b[20:], extentAD(0, 300))
		}))
		res, err := readVDS(testReader(t, im, im.Size()), desc.ExtentAD{Length: 16 * sectorSize, Location: uint32(m.PVD)})
		if err != nil {
			t.Fatal(err)
		}
		if res.count != 5 {
			t.Errorf("%d descriptors, want 5", res.count)
		}
	})

	t.Run("limit", func(t *testing.T) {
		// 65 pointers, each to the next sector: one more than maxVDPs.
		im := udftest.NewImage(512)
		for i := range uint64(maxVDPs + 1) {
			n := 100 + i
			im.SetSector(n, vdSector(desc.TagVDP, n, func(b []byte) {
				copy(b[20:], extentAD(sectorSize, uint32(n+1)))
			}))
		}
		_, err := readVDS(testReader(t, im, im.Size()), desc.ExtentAD{Length: sectorSize, Location: 100})
		if ce := wantCorrupt(t, err); ce.Reason != "limit" {
			t.Errorf("Reason %q, want limit", ce.Reason)
		}
	})
}

func TestReadVDS_VDPLoop(t *testing.T) {
	for _, tt := range []struct {
		name   string
		target uint64 // where the pointer in place of the PD points
	}{
		{"back to the start", 32},
		{"to itself", 34},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{})
			m := lay.MainVDS
			im.SetSector(m.PD, vdSector(desc.TagVDP, m.PD, func(b []byte) {
				copy(b[20:], extentAD(16*sectorSize, uint32(tt.target)))
			}))
			done := make(chan error, 1)
			go func() {
				_, err := readVDS(testReader(t, im, im.Size()), desc.ExtentAD{Length: 16 * sectorSize, Location: uint32(m.PVD)})
				done <- err
			}()
			select {
			case err := <-done:
				if ce := wantCorrupt(t, err); ce.Reason == "limit" {
					t.Errorf("loop reported as the VDP limit: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("readVDS did not return")
			}
		})
	}
}

func TestReadVDS_VDPLoopBackward(t *testing.T) {
	// A at 100 points to B at 50, B points back to A.
	im := udftest.NewImage(512)
	im.SetSector(100, vdSector(desc.TagVDP, 100, func(b []byte) { copy(b[20:], extentAD(16*sectorSize, 50)) }))
	im.SetSector(50, vdSector(desc.TagVDP, 50, func(b []byte) { copy(b[20:], extentAD(16*sectorSize, 100)) }))
	_, err := readVDS(testReader(t, im, im.Size()), desc.ExtentAD{Length: 16 * sectorSize, Location: 100})
	if ce := wantCorrupt(t, err); ce.Reason == "limit" || ce.Section != "ECMA-167 3/10.3.3" {
		t.Errorf("error %v, want a loop at ECMA-167 3/10.3.3", err)
	}
}

func TestReadVDS_DescriptorLimit(t *testing.T) {
	const start = 32
	fill := func(n int) *udftest.Image {
		im := udftest.NewImage(uint64(start + n + 16))
		for i := range n {
			s := uint64(start + i)
			im.SetSector(s, vdSector(desc.TagIUVD, s, nil))
		}
		return im
	}
	ext := func(n int) desc.ExtentAD { return desc.ExtentAD{Length: uint32(n) * sectorSize, Location: start} }

	im := fill(maxVDSDescriptors)
	res, err := readVDS(testReader(t, im, im.Size()), ext(maxVDSDescriptors))
	if err != nil {
		t.Fatalf("%d descriptors: %v", maxVDSDescriptors, err)
	}
	if res.count != maxVDSDescriptors {
		t.Errorf("count %d, want %d", res.count, maxVDSDescriptors)
	}

	im = fill(maxVDSDescriptors + 1)
	_, err = readVDS(testReader(t, im, im.Size()), ext(maxVDSDescriptors+1))
	if ce := wantCorrupt(t, err); ce.Reason != "limit" {
		t.Errorf("Reason %q, want limit", ce.Reason)
	}
}

func TestReadVDS_Damage(t *testing.T) {
	ext := desc.ExtentAD{Length: 16 * sectorSize, Location: 32}
	for _, tt := range []struct {
		name  string
		patch func(im *udftest.Image, m udftest.VDS)
	}{
		{"tag checksum", func(im *udftest.Image, m udftest.VDS) {
			s := im.Sector(m.PD)
			s[5] ^= 1
			im.SetSector(m.PD, s)
		}},
		{"tag location", func(im *udftest.Image, m udftest.VDS) {
			putU32(im, m.PD, 12, 7)
			im.Retag(m.PD, 0)
		}},
		{"not a volume descriptor", func(im *udftest.Image, m udftest.VDS) {
			im.SetSector(m.USD, vdSector(desc.TagLVID, m.USD, nil))
		}},
		{"anchor inside the sequence", func(im *udftest.Image, m udftest.VDS) {
			im.SetSector(m.USD, vdSector(desc.TagAVDP, m.USD, nil))
		}},
		{"garbage", func(im *udftest.Image, m udftest.VDS) {
			s := make([]byte, sectorSize)
			s[3] = 1
			im.SetSector(m.USD, s)
		}},
		{"IUVD CRC", func(im *udftest.Image, m udftest.VDS) { damage(im, m.IUVD) }},
		{"USD CRC", func(im *udftest.Image, m udftest.VDS) {
			s := im.Sector(m.USD)
			s[20] ^= 1
			im.SetSector(m.USD, s)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{})
			tt.patch(im, lay.MainVDS)
			_, err := readVDS(testReader(t, im, im.Size()), ext)
			ce := wantCorrupt(t, err)
			if ce.Offset < 32*sectorSize || ce.Offset >= 48*sectorSize {
				t.Errorf("Offset %d is not in the main VDS", ce.Offset)
			}
			v, err := openVolume(t, im, im.Size())
			if err != nil {
				t.Fatal(err)
			}
			if !v.usedReserve {
				t.Error("usedReserve is false")
			}
		})
	}

	t.Run("unrecorded sector ends the extent", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		im.SetSector(lay.MainVDS.USD, nil)
		damage(im, lay.MainVDS.TD) // after the end: not read
		res, err := readVDS(testReader(t, im, im.Size()), ext)
		if err != nil {
			t.Fatal(err)
		}
		if res.count != 4 {
			t.Errorf("count %d, want 4", res.count)
		}
	})

	t.Run("terminating descriptor ends the sequence", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		garbage := make([]byte, sectorSize)
		garbage[0] = 0xAA
		im.SetSector(lay.MainVDS.TD+1, garbage) // after the TD: not read
		res, err := readVDS(testReader(t, im, im.Size()), ext)
		if err != nil {
			t.Fatal(err)
		}
		if res.count != 6 {
			t.Errorf("count %d, want 6", res.count)
		}
	})

	t.Run("end of extent", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		damage(im, lay.MainVDS.LVD) // beyond the 3 sector extent
		res, err := readVDS(testReader(t, im, im.Size()), desc.ExtentAD{Length: 3 * sectorSize, Location: 32})
		if err != nil {
			t.Fatal(err)
		}
		if res.count != 3 || len(res.pds) != 1 || len(res.lvds) != 0 {
			t.Errorf("count %d, %d PDs, %d LVDs; want 3, 1, 0", res.count, len(res.pds), len(res.lvds))
		}
	})

	t.Run("extent beyond the image", func(t *testing.T) {
		im := udftest.NewImage(40)
		im.SetSector(39, vdSector(desc.TagIUVD, 39, nil))
		_, err := readVDS(testReader(t, im, im.Size()), desc.ExtentAD{Length: 4 * sectorSize, Location: 39})
		wantCorrupt(t, err)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("error %v does not match io.ErrUnexpectedEOF", err)
		}
	})
}

func TestRevision_Gate(t *testing.T) {
	for _, rev := range []uint16{0x0102, 0x0150, 0x0200, 0x0201, 0x0250, 0x0260} {
		t.Run("accepted "+hex4(rev), func(t *testing.T) {
			im, _ := buildImage(t, udftest.Spec{Revision: rev})
			v, err := openVolume(t, im, im.Size())
			if err != nil {
				t.Fatal(err)
			}
			if v.revision != rev {
				t.Errorf("revision %#04x, want %#04x", v.revision, rev)
			}
		})
	}
	for _, rev := range []uint16{0x0100, 0x0103, 0x0300} {
		t.Run("rejected "+hex4(rev), func(t *testing.T) {
			im, _ := buildImage(t, udftest.Spec{Revision: rev})
			_, err := openVolume(t, im, im.Size())
			if ue := wantUnsupported(t, err, "UDF revision"); ue.Revision != rev {
				t.Errorf("Revision %#04x, want %#04x", ue.Revision, rev)
			}
		})
	}
	t.Run("LVID minimum read revision 3.00", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		putU16(im, lay.LVID, 80+8*1+40, 0x0300) // one partition map
		im.Retag(lay.LVID, 0)
		_, err := openVolume(t, im, im.Size())
		if ue := wantUnsupported(t, err, "minimum UDF read revision"); ue.Revision != 0x0300 {
			t.Errorf("Revision %#04x, want 0x0300", ue.Revision)
		}
	})

	lvd := func(rev uint16) desc.LVD {
		return desc.LVD{Domain: desc.ParseEntityID(udftest.EntityID("*OSTA UDF Compliant", udftest.DomainSuffix(rev, 0)))}
	}
	lvid := func(minRead uint16) *desc.LVID {
		return &desc.LVID{Impl: &desc.LVIDImplUse{MinRead: minRead}}
	}
	for _, tt := range []struct {
		name    string
		lvd     desc.LVD
		lvid    *desc.LVID
		wantErr bool
		wantRev uint16 // UnsupportedError.Revision when wantErr
	}{
		{"no LVID", lvd(0x0250), nil, false, 0},
		{"LVID without implementation use", lvd(0x0250), &desc.LVID{}, false, 0},
		{"min read 2.60", lvd(0x0102), lvid(0x0260), false, 0},
		{"min read 2.61", lvd(0x0250), lvid(0x0261), true, 0x0261},
		{"domain 0x0000", lvd(0), nil, true, 0},
		{"domain 0x0251", lvd(0x0251), nil, true, 0x0251},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rev, err := checkRevision(tt.lvd, tt.lvid)
			if !tt.wantErr {
				if err != nil || rev != tt.lvd.Domain.UDFRevision() {
					t.Errorf("checkRevision = %#04x, %v", rev, err)
				}
				return
			}
			var ue *UnsupportedError
			if !errors.As(err, &ue) || ue.Revision != tt.wantRev {
				t.Errorf("checkRevision = %v, want an *UnsupportedError with Revision %#04x", err, tt.wantRev)
			}
		})
	}
}

// hex4 formats a BCD revision as four hex digits.
func hex4(rev uint16) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[rev>>12], digits[rev>>8&15], digits[rev>>4&15], digits[rev&15]})
}

func TestLVD_BlockSize4096(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{})
	for _, n := range []uint64{lay.MainVDS.LVD, lay.ReserveVDS.LVD} {
		putU32(im, n, 212, 4096)
		im.Retag(n, 0)
	}
	_, err := openVolume(t, im, im.Size())
	if ue := wantUnsupported(t, err, "logical block size"); ue.Section != "UDF 2.50 2.2.4.2" {
		t.Errorf("Section %q", ue.Section)
	}
}

func TestLVD_ForeignDomain(t *testing.T) {
	for _, tt := range []struct {
		name   string
		entity []byte // the 32-byte Domain Identifier at LVD byte 216
	}{
		{"*Foreign Domain", udftest.EntityID("*Foreign Domain", udftest.DomainSuffix(0x0250, 0))},
		{"*OSTA UDF Compliant2", udftest.EntityID("*OSTA UDF Compliant2", udftest.DomainSuffix(0x0250, 0))},
		// All zero: UDF 2.50 2.2.4.3 says the field is then ignored, and its
		// NOTE lets an implementation deny access; this one does.
		{"all zero", make([]byte, 32)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{})
			for _, n := range []uint64{lay.MainVDS.LVD, lay.ReserveVDS.LVD} {
				im.Patch(n, 216, tt.entity)
				im.Retag(n, 0)
			}
			if _, err := openVolume(t, im, im.Size()); !errors.Is(err, ErrNotUDF) {
				t.Fatalf("readVolume = %v, want ErrNotUDF", err)
			}
		})
	}
}

// A partition that extends past the end of the image does not fail the
// volume: the image is truncated, the volume is recorded as such, and reads
// past the end fail on their own (design 6.2).
func TestVolume_Truncated(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			v, err := openVolume(t, im, im.Size/2)
			if err != nil {
				t.Fatalf("fixture cut in half: %v", err)
			}
			if !v.truncated {
				t.Error("truncated not set")
			}
		})
	}
	t.Run("builder, one sector short", func(t *testing.T) {
		// Anchors 256 and N minus 256 survive; the partition ends after the
		// new last sector.
		im, lay := buildImage(t, udftest.Spec{Anchors: udftest.Anchor256 | udftest.AnchorN256 | udftest.AnchorN, ReserveVDS: udftest.ReserveLow})
		end := uint64(lay.PartitionStart) + uint64(lay.PartitionLength)
		v, err := openVolume(t, im, int64(end)*sectorSize)
		if err != nil {
			t.Fatalf("image ending at the partition end: %v", err)
		}
		if v.anchor != 256 || v.truncated {
			t.Errorf("anchor %d truncated %v, want 256 false", v.anchor, v.truncated)
		}
		v, err = openVolume(t, im, int64(end-1)*sectorSize)
		if err != nil {
			t.Fatalf("image one sector short: %v", err)
		}
		if !v.truncated {
			t.Error("truncated not set")
		}
	})
}

func TestVolume_TwoLogicalVolumes(t *testing.T) {
	im, lay := buildImage(t, udftest.Spec{})
	m := lay.MainVDS
	moveDescriptor(im, m.TD, m.TD+1)
	moveDescriptor(im, m.LVD, m.TD)
	im.Patch(m.TD, 84, udftest.DString("OTHER LV", 128, 8))
	im.Retag(m.TD, 0)
	_, err := openVolume(t, im, im.Size())
	wantUnsupported(t, err, "multiple logical volumes")
}

func TestVolume_MultiVolume(t *testing.T) {
	for _, tt := range []struct {
		name  string
		patch func(im *udftest.Image, m udftest.VDS)
	}{
		{"PVD volume sequence number 2", func(im *udftest.Image, m udftest.VDS) {
			putU16(im, m.PVD, 56, 2)
			putU16(im, m.PVD, 58, 2)
			im.Retag(m.PVD, 0)
		}},
		{"PVD and every map on volume 2", func(im *udftest.Image, m udftest.VDS) {
			putU16(im, m.PVD, 56, 2)
			putU16(im, m.PVD, 58, 2)
			im.Retag(m.PVD, 0)
			putU16(im, m.LVD, 440+2, 2)
			putU16(im, m.LVD, 440+6+36, 2)
			im.Retag(m.LVD, 0)
		}},
		{"map on volume 2", func(im *udftest.Image, m udftest.VDS) {
			putU16(im, m.LVD, 440+2, 2)
			im.Retag(m.LVD, 0)
		}},
		{"metadata map on volume 2", func(im *udftest.Image, m udftest.VDS) {
			putU16(im, m.LVD, 440+6+36, 2)
			im.Retag(m.LVD, 0)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			im, lay := buildImage(t, udftest.Spec{Metadata: true})
			tt.patch(im, lay.MainVDS)
			_, err := openVolume(t, im, im.Size())
			if ue := wantUnsupported(t, err, "multi-volume set"); ue.Section != "ECMA-167 3/8.6" {
				t.Errorf("Section %q", ue.Section)
			}
		})
	}
}

func TestVolume_Partitions(t *testing.T) {
	t.Run("map without a Partition Descriptor", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		for _, n := range []uint64{lay.MainVDS.LVD, lay.ReserveVDS.LVD} {
			putU16(im, n, 440+4, 7)
			im.Retag(n, 0)
		}
		_, err := openVolume(t, im, im.Size())
		wantCorrupt(t, err)
	})
	t.Run("map without a Partition Descriptor in the main sequence only", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		putU16(im, lay.MainVDS.PD, 22, 7) // the PD numbers partition 7, the map names 0
		im.Retag(lay.MainVDS.PD, 0)
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if !v.usedReserve {
			t.Error("usedReserve is false")
		}
	})
	t.Run("partition contents", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		im.Patch(lay.MainVDS.PD, 24, udftest.EntityID("+FDC01", nil))
		im.Retag(lay.MainVDS.PD, 0)
		_, err := openVolume(t, im, im.Size())
		if ue := wantUnsupported(t, err, "partition contents"); ue.Section != "ECMA-167 3/10.5.5" {
			t.Errorf("Section %q", ue.Section)
		}
	})
	t.Run("unreferenced partition", func(t *testing.T) {
		// A second PD, number 9, not named by any map and lying beyond
		// the image with foreign contents, does not stop reading.
		im, lay := buildImage(t, udftest.Spec{})
		m := lay.MainVDS
		moveDescriptor(im, m.TD, m.TD+1)
		moveDescriptor(im, m.PD, m.TD)
		putU16(im, m.TD, 22, 9)
		im.Patch(m.TD, 24, udftest.EntityID("+FDC01", nil))
		putU32(im, m.TD, 188, 1<<31)
		im.Retag(m.TD, 0)
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if len(v.pds) != 2 {
			t.Errorf("%d PDs, want 2", len(v.pds))
		}
	})
}

func TestReadLVID_ChainAndLoop(t *testing.T) {
	const next = 100
	ext := func(lay *udftest.Layout) desc.ExtentAD {
		return desc.ExtentAD{Length: 4 * sectorSize, Location: uint32(lay.LVID)}
	}
	files := 80 + 8 + 32 // Number of Files of a volume with one partition map

	t.Run("single", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		l, err := readLVID(testReader(t, im, im.Size()), ext(lay))
		if err != nil {
			t.Fatal(err)
		}
		if l == nil || l.Impl == nil || l.Impl.Files != lay.Files || l.Impl.Dirs != lay.Dirs {
			t.Errorf("LVID %+v, want files %d dirs %d", l, lay.Files, lay.Dirs)
		}
	})

	t.Run("chain", func(t *testing.T) {
		// LVID at 64 names the extent at 100, whose LVID (999 files) is
		// followed by a TD; the TD at 65 is not processed (ECMA-167 3/8.8.2).
		im, lay := buildImage(t, udftest.Spec{})
		moveDescriptor(im, lay.LVID, next)
		putU32(im, next, files, 999)
		im.Retag(next, 0)
		moveDescriptor(im, lay.LVID+1, next+1)
		im.Patch(lay.LVID, 32, extentAD(4*sectorSize, next))
		im.Retag(lay.LVID, 0)
		damage(im, lay.LVID+1)
		l, err := readLVID(testReader(t, im, im.Size()), ext(lay))
		if err != nil {
			t.Fatal(err)
		}
		if l.Impl.Files != 999 || l.Tag.Location != next {
			t.Errorf("prevailing LVID at %d with %d files, want %d with 999", l.Tag.Location, l.Impl.Files, next)
		}
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if v.lvid == nil || v.lvid.Impl.Files != 999 {
			t.Errorf("volume LVID %+v", v.lvid)
		}
	})

	t.Run("last before an unrecorded sector", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		moveDescriptor(im, lay.LVID, lay.LVID+1)
		putU32(im, lay.LVID+1, files, 5)
		im.Retag(lay.LVID+1, 0)
		l, err := readLVID(testReader(t, im, im.Size()), ext(lay))
		if err != nil {
			t.Fatal(err)
		}
		if l.Impl.Files != 5 {
			t.Errorf("%d files, want 5 (the second LVID)", l.Impl.Files)
		}
	})

	t.Run("loop", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		moveDescriptor(im, lay.LVID, next)
		im.Patch(lay.LVID, 32, extentAD(4*sectorSize, next))
		im.Retag(lay.LVID, 0)
		im.Patch(next, 32, extentAD(4*sectorSize, uint32(lay.LVID)))
		im.Retag(next, 0)
		done := make(chan error, 1)
		go func() {
			_, err := readLVID(testReader(t, im, im.Size()), ext(lay))
			done <- err
		}()
		select {
		case err := <-done:
			if ce := wantCorrupt(t, err); ce.Reason == "limit" {
				t.Errorf("loop reported as the extent limit: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("readLVID did not return")
		}
		// A damaged integrity sequence does not fail the volume; the last
		// LVID verified before the damage is kept (ECMA-167 3/8.8.2).
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if v.lvid == nil || v.lvid.Tag.Location != next {
			t.Errorf("volume LVID %+v, want the one at %d", v.lvid, next)
		}
	})

	t.Run("extent limit", func(t *testing.T) {
		// A chain of k LVIDs, each in an extent of its own that the one
		// before names; the last names no further extent.
		src, lay := buildImage(t, udftest.Spec{})
		chain := func(k int) error {
			im := udftest.NewImage(512)
			for i := range uint64(k) {
				n := 100 + i
				im.SetSector(n, src.Sector(lay.LVID))
				putU32(im, n, 12, uint32(n))
				if i+1 < uint64(k) {
					im.Patch(n, 32, extentAD(sectorSize, uint32(n+1)))
				}
				im.Retag(n, 0)
			}
			l, err := readLVID(testReader(t, im, im.Size()), desc.ExtentAD{Length: sectorSize, Location: 100})
			if err == nil && l.Tag.Location != uint32(100+k-1) {
				t.Errorf("%d extents: prevailing LVID at %d", k, l.Tag.Location)
			}
			return err
		}
		if err := chain(maxLVIDExtents); err != nil {
			t.Errorf("%d extents: %v", maxLVIDExtents, err)
		}
		if ce := wantCorrupt(t, chain(maxLVIDExtents+1)); ce.Reason != "limit" {
			t.Errorf("Reason %q, want limit", ce.Reason)
		}
	})

	t.Run("damaged", func(t *testing.T) {
		im, lay := buildImage(t, udftest.Spec{})
		damage(im, lay.LVID)
		_, err := readLVID(testReader(t, im, im.Size()), ext(lay))
		wantCorrupt(t, err)
		v, err := openVolume(t, im, im.Size())
		if err != nil {
			t.Fatal(err)
		}
		if v.lvid != nil {
			t.Errorf("volume LVID %+v, want nil", v.lvid)
		}
	})

	t.Run("damaged later extent keeps the earlier LVID", func(t *testing.T) {
		// The LVID at 64 requires UDF 3.00 to read and names an extent at
		// 100 that holds garbage: the gate still sees 3.00.
		im, lay := buildImage(t, udftest.Spec{})
		putU16(im, lay.LVID, 80+8+40, 0x0300)
		im.Patch(lay.LVID, 32, extentAD(4*sectorSize, next))
		im.Retag(lay.LVID, 0)
		garbage := make([]byte, sectorSize)
		garbage[0] = 0xAA
		im.SetSector(next, garbage)
		l, err := readLVID(testReader(t, im, im.Size()), ext(lay))
		wantCorrupt(t, err)
		if l == nil || uint64(l.Tag.Location) != lay.LVID {
			t.Errorf("readLVID returned %+v with the error, want the LVID at %d", l, lay.LVID)
		}
		_, err = openVolume(t, im, im.Size())
		if ue := wantUnsupported(t, err, "minimum UDF read revision"); ue.Revision != 0x0300 {
			t.Errorf("Revision %#04x, want 0x0300", ue.Revision)
		}
	})

	t.Run("no integrity extent", func(t *testing.T) {
		im, _ := buildImage(t, udftest.Spec{})
		l, err := readLVID(testReader(t, im, im.Size()), desc.ExtentAD{})
		if err != nil || l != nil {
			t.Errorf("readLVID of an empty extent = %+v, %v", l, err)
		}
	})
}
