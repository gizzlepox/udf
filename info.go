package udf

import (
	"io/fs"
	"time"

	"github.com/gizzlepox/udf/internal/cs0"
	"github.com/gizzlepox/udf/internal/desc"
)

// VolumeInfo describes the volume an FS reads: identifiers of the
// prevailing Primary and Logical Volume Descriptors (ECMA-167 3/8.4.3) and
// the UDF revisions. Identifiers are dstrings decoded strictly (ECMA-167
// 1/7.2.12, UDF 2.50 2.1.3); an invalid one is left empty.
type VolumeInfo struct {
	VolumeID         string    // Volume Identifier of the PVD (ECMA-167 3/10.1.4)
	VolumeSetID      string    // Volume Set Identifier of the PVD (3/10.1.11)
	LogicalVolumeID  string    // Logical Volume Identifier of the LVD (3/10.6.4)
	Revision         uint16    // UDF revision of the LVD Domain Identifier, BCD (UDF 2.50 2.1.5.3)
	MinReadRevision  uint16    // Minimum UDF Read Revision of the LVID, BCD (UDF 2.50 2.2.6.4); 0 without a valid LVID
	RecordingTime    time.Time // Recording Date and Time of the PVD (3/10.1.17) in UTC; zero if invalid
	ImplementationID string    // Identifier of the PVD Implementation Identifier (3/10.1.18) without trailing NULs
	BlockSize        int       // logical block size, always 2048 (UDF 2.50 2.2.4.2)
}

// volumeInfo collects the VolumeInfo of v (design 7, decision 9).
func volumeInfo(v *volume) VolumeInfo {
	info := VolumeInfo{
		VolumeID:         dstring(v.pvd.VolumeID[:]),
		VolumeSetID:      dstring(v.pvd.VolumeSetID[:]),
		LogicalVolumeID:  dstring(v.lvd.LogicalVolumeID[:]),
		Revision:         v.revision,
		RecordingTime:    utc(v.pvd.Recorded),
		ImplementationID: v.pvd.ImplID.String(),
		BlockSize:        sectorSize,
	}
	if v.lvid != nil && v.lvid.Impl != nil {
		info.MinReadRevision = v.lvid.Impl.MinRead
	}
	return info
}

// dstring decodes a dstring field (ECMA-167 1/7.2.12, UDF 2.50 2.1.3), or
// returns "" when it is invalid (design 3.3, quirk 3).
func dstring(field []byte) string {
	s, err := cs0.DString(field)
	if err != nil {
		return ""
	}
	return s
}

// utc converts a timestamp (ECMA-167 1/7.3) to UTC, applying its time
// zone; the unspecified time zone -2047 is read as UTC (UDF 2.50 2.1.4.1
// NOTE). An invalid timestamp gives the zero time.
func utc(ts desc.Timestamp) time.Time {
	t, ok := ts.Time()
	if !ok {
		return time.Time{}
	}
	return t.UTC()
}

// EntryInfo is what FileInfo.Sys returns: the attributes of the File Entry
// (ECMA-167 4/14.9) or Extended File Entry (4/14.17) of a file and of the
// File Identifier Descriptor that names it (4/14.4). Times are in UTC.
type EntryInfo struct {
	FileType     uint8     // File Type of the ICB Tag (ECMA-167 4/14.6.6)
	UID, GID     uint32    // Uid and Gid (4/14.9.3, 4/14.9.4); 0xFFFFFFFF means none (UDF 2.50 3.3.3.1, 3.3.3.2)
	LinkCount    uint16    // File Link Count (4/14.9.6)
	UniqueID     uint64    // Unique Id (4/14.9.18, 4/14.17.21)
	Hidden       bool      // Existence bit of the FID (4/14.4.3); hidden files are listed (UDF 2.50 3.3.1.1.2)
	AccessTime   time.Time // Access Date and Time (4/14.9.12, 4/14.17.13)
	AttrTime     time.Time // Attribute Date and Time (4/14.9.14, 4/14.17.16)
	CreationTime time.Time // Creation Date and Time of an Extended File Entry (4/14.17.15); zero for a File Entry
	Extended     bool      // the entry is an Extended File Entry
}

// fileInfo is the fs.FileInfo of a file: its entry, the name it was
// reached by, the Existence bit of its FID, and the ICBs the hierarchy
// checks of checkDir need.
type fileInfo struct {
	name        string
	e           *entry
	hidden      bool
	icb, parent desc.LBAddr // ICB of the file and of the directory it was reached from (ECMA-167 4/8.6)
}

// Name returns the last element of the path the file was reached by, or
// "." for the root.
func (fi fileInfo) Name() string { return fi.name }

// Size returns the Information Length (ECMA-167 4/14.9.10).
func (fi fileInfo) Size() int64 { return fi.e.size }

// Mode returns the mode built by mode.
func (fi fileInfo) Mode() fs.FileMode { return mode(fi.e) }

// ModTime returns the Modification Date and Time (ECMA-167 4/14.9.13,
// 4/14.17.14) in UTC (design 7, decision 5).
func (fi fileInfo) ModTime() time.Time { return utc(fi.e.raw.Modification) }

// IsDir reports whether the file is a directory (file type 4, ECMA-167
// 4/14.6.6).
func (fi fileInfo) IsDir() bool { return fi.e.fileType == fileTypeDirectory }

// Sys returns an *EntryInfo.
func (fi fileInfo) Sys() any {
	r := &fi.e.raw
	ei := &EntryInfo{
		FileType: fi.e.fileType, UID: r.UID, GID: r.GID, LinkCount: r.LinkCount, UniqueID: r.UniqueID,
		Hidden: fi.hidden, AccessTime: utc(r.Access), AttrTime: utc(r.Attribute), Extended: r.Extended,
	}
	if r.Extended {
		ei.CreationTime = utc(r.Creation)
	}
	return ei
}

// String formats the file info as fs.FormatFileInfo does.
func (fi fileInfo) String() string { return fs.FormatFileInfo(fi) }

// dirEntry is the fs.DirEntry of a directory listing: the file itself,
// symbolic links not followed.
type dirEntry struct{ fi fileInfo }

// Name returns the name of the entry in its directory.
func (d dirEntry) Name() string { return d.fi.name }

// IsDir reports whether the entry is a directory.
func (d dirEntry) IsDir() bool { return d.fi.IsDir() }

// Type returns the type bits of the mode.
func (d dirEntry) Type() fs.FileMode { return d.fi.Mode().Type() }

// Info returns the fs.FileInfo of the entry.
func (d dirEntry) Info() (fs.FileInfo, error) { return d.fi, nil }

// String formats the entry as fs.FormatDirEntry does.
func (d dirEntry) String() string { return fs.FormatDirEntry(d) }

// Permissions bits (ECMA-167 4/14.9.5, figure 4/22; UDF 2.50 3.3.3.3) and
// ICB Tag Flags bits (ECMA-167 4/14.6.8; UDF 2.50 3.3.2.1.3) that mode maps.
var (
	permBits = [...]struct {
		bit  uint32
		mode fs.FileMode
	}{
		{1 << 12, 0o400}, {1 << 11, 0o200}, {1 << 10, 0o100}, // owner read, write, execute
		{1 << 7, 0o040}, {1 << 6, 0o020}, {1 << 5, 0o010}, // group
		{1 << 2, 0o004}, {1 << 1, 0o002}, {1 << 0, 0o001}, // other
	}
	flagBits = [...]struct {
		bit  uint16
		mode fs.FileMode
	}{{1 << 6, fs.ModeSetuid}, {1 << 7, fs.ModeSetgid}, {1 << 8, fs.ModeSticky}}
)

// mode returns the fs.FileMode of e (design 7, decision 4). The read,
// write and execute bits of owner, group and other are Permissions bits
// 12, 11, 10, 7, 6, 5 and 2, 1, 0 (ECMA-167 4/14.9.5); the change
// attribute and delete bits (13, 14, 8, 9, 3, 4) have no io/fs equivalent
// and are dropped (UDF 2.50 3.3.3.3). Write bits are reported as recorded
// although the file system is read-only. Setuid, setgid and sticky are ICB
// Tag Flags bits 6, 7 and 8 (ECMA-167 4/14.6.8; UDF 2.50 3.3.2.1.3 maps
// them to the UNIX bits). The type bits follow the File Type (ECMA-167
// 4/14.6.6): 4 directory, 12 symbolic link, 6 block device, 7 character
// device, 9 FIFO, 10 socket, 249 real-time file (UDF 2.50 2.3.5.2.1, not
// readable: irregular); 0 and 5 are regular files.
func mode(e *entry) fs.FileMode {
	var m fs.FileMode
	for _, b := range permBits {
		if e.raw.Permissions&b.bit != 0 {
			m |= b.mode
		}
	}
	for _, b := range flagBits {
		if e.raw.ICB.Flags&b.bit != 0 {
			m |= b.mode
		}
	}
	switch e.fileType {
	case fileTypeDirectory:
		m |= fs.ModeDir
	case fileTypeSymlink:
		m |= fs.ModeSymlink
	case fileTypeBlockDevice:
		m |= fs.ModeDevice
	case fileTypeCharDevice:
		m |= fs.ModeDevice | fs.ModeCharDevice
	case fileTypeFIFO:
		m |= fs.ModeNamedPipe
	case fileTypeSocket:
		m |= fs.ModeSocket
	case fileTypeRealTime:
		m |= fs.ModeIrregular
	}
	return m
}
