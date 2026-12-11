package udf

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strconv"

	"github.com/gizzlepox/udf/internal/cs0"
	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// dirent is one live entry of a directory: a File Identifier Descriptor
// (ECMA-167 4/14.4; UDF 2.50 2.3.4) without the Parent or Deleted bit.
type dirent struct {
	name       string      // final io/fs name (recorded or translated, UDF 2.50 4.2.2.1.5)
	translated bool        // name was made by the translation
	icb        desc.LongAD // ICB of the file (4/14.4.5)
	isDir      bool        // Directory bit (4/14.4.3); checked against the entry's file type by the caller
	hidden     bool        // Existence bit (4/14.4.3; UDF 2.50 3.3.1.1)
}

// directory is a parsed directory (ECMA-167 4/8.6).
type directory struct {
	entries   []dirent       // FID order, deleted and parent FIDs removed
	byName    map[string]int // listed names, then decoded identifiers of translated entries where free
	parent    desc.LBAddr    // ICB of the first live parent FID (4/14.4.3), when hasParent
	hasParent bool
	entry     *entry // the entry of the directory (set by FS.loadDir)
	selfLink  int    // index of an entry with the Directory bit naming the directory itself, or -1 (set by FS.loadDir)
}

// lookup returns the entry listed as name; failing that, the translated
// entry whose decoded identifier is name (UDF 2.50 4.2.2.1).
func (d *directory) lookup(name string) (dirent, bool) {
	i, ok := d.byName[name]
	if !ok {
		return dirent{}, false
	}
	return d.entries[i], true
}

// fsdSection is the clause of the File Set Descriptor Sequence.
const fsdSection = "ECMA-167 4/8.3.1"

// fsdAt is a File Set Descriptor and the address it was read from.
type fsdAt struct {
	fsd desc.FSD
	at  desc.LBAddr
}

// readFileSet reads the File Set Descriptor Sequence (ECMA-167 4/8.3.1)
// from the extent the File Set Descriptor long_ad of the Logical Volume
// Descriptor names (4/3.1; UDF 2.50 2.2.4.4) and returns the prevailing
// descriptor of the default file set (design 6.5).
//
// The blocks of an extent are read in order. An extent ends at an
// unrecorded block (all zero, or every block of an extent of type 1 or 2,
// 4/14.14.1.1), at a Terminating Descriptor (4/14.2), at its end, or at a
// File Set Descriptor whose Next Extent (4/14.1.17) has a length other than
// 0, where the sequence continues; a Next Extent of length 0 specifies no
// extent. Any other descriptor, or one that fails verification with its
// block as Tag Location (4/7.2.8; in the metadata partition the metadata
// block, UDF 2.50 2.3.10 NOTE), is a *CorruptError. At most 64 extents and
// 256 File Set Descriptors are read, and a block reached twice is a loop
// (*CorruptError; design 9).
//
// Of the descriptors with one file set number the one with the highest
// file set descriptor number prevails (4/8.3.1); the default file set is
// the one with the highest file set number (UDF 2.50 2.3.2). Its Root
// Directory ICB must be specified (4/14.1.15). The dstring identifiers are
// not decoded (design 3.3, quirk 3).
func (s *space) readFileSet() (desc.FSD, error) {
	ext := s.vol.lvd.FileSet
	prevailing := map[uint32]fsdAt{}
	seen := map[desc.LBAddr]bool{}
	fsds, extents := 0, 0
	for ext.Length > 0 {
		extents++
		if extents > maxFSDExtents {
			return desc.FSD{}, &udferr.CorruptError{
				Structure: "File Set Descriptor", Section: fsdSection, Offset: s.blockOffset(ext.Location), Reason: "limit",
			}
		}
		var next desc.LongAD
		blocks := (uint64(ext.Length) + sectorSize - 1) / sectorSize
		if ext.Type != desc.Recorded {
			blocks = 0 // an extent not recorded starts with an unrecorded block
		}
		for i := range blocks {
			if uint64(ext.Location.Block)+i > 0xFFFFFFFF {
				return desc.FSD{}, udferr.Corrupt("File Set Descriptor", "ECMA-167 4/14.1.17",
					"extent passes the largest logical block number")
			}
			at := desc.LBAddr{Block: ext.Location.Block + uint32(i), Partition: ext.Location.Partition}
			if seen[at] {
				return desc.FSD{}, &udferr.CorruptError{
					Structure: "File Set Descriptor", Section: fsdSection, Offset: s.blockOffset(at),
					Reason: "block " + strconv.FormatUint(uint64(at.Block), 10) + " of partition " +
						strconv.Itoa(int(at.Partition)) + " is reached twice (loop)",
				}
			}
			seen[at] = true
			fsd, end, err := s.readFSDBlock(at)
			if err != nil {
				return desc.FSD{}, err
			}
			if end {
				break
			}
			fsds++
			if fsds > maxFileSetDescriptors {
				return desc.FSD{}, &udferr.CorruptError{
					Structure: "File Set Descriptor", Section: fsdSection, Offset: s.blockOffset(at), Reason: "limit",
				}
			}
			if p, ok := prevailing[fsd.FileSetNumber]; !ok || fsd.FileSetDescNumber > p.fsd.FileSetDescNumber {
				prevailing[fsd.FileSetNumber] = fsdAt{fsd, at}
			}
			if fsd.Next.Length > 0 {
				next = fsd.Next
				break
			}
		}
		ext = next
	}
	if len(prevailing) == 0 {
		return desc.FSD{}, &udferr.CorruptError{
			Structure: "File Set Descriptor", Section: fsdSection, Offset: s.blockOffset(s.vol.lvd.FileSet.Location),
			Reason: "the File Set Descriptor Sequence holds no File Set Descriptor",
		}
	}
	var def fsdAt
	first := true
	for n := range prevailing {
		if first || n > def.fsd.FileSetNumber {
			def, first = prevailing[n], false
		}
	}
	if def.fsd.Root.Length == 0 {
		return desc.FSD{}, &udferr.CorruptError{
			Structure: "File Set Descriptor", Section: "ECMA-167 4/14.1.15", Offset: s.blockOffset(def.at),
			Reason: "no Root Directory ICB is specified",
		}
	}
	return def.fsd, nil
}

// readFSDBlock reads block at of the File Set Descriptor Sequence (ECMA-167
// 4/8.3.1): a File Set Descriptor (4/14.1), or end true for an unrecorded
// (all zero) block or a Terminating Descriptor (4/14.2). Any other
// descriptor is a *CorruptError.
func (s *space) readFSDBlock(at desc.LBAddr) (fsd desc.FSD, end bool, err error) {
	_, err = s.readDescriptor(at.Partition, at.Block, "File Set Descriptor", "ECMA-167 4/14.1",
		func(blk []byte, loc uint32) error {
			end = false
			if isZero(blk) {
				end = true
				return nil
			}
			t, err := desc.ParseTag(blk)
			if err != nil {
				return err
			}
			switch t.ID {
			case desc.TagFSD:
				fsd, err = desc.ParseFSD(blk, loc)
				return err
			case desc.TagTD:
				end = true
				_, err = desc.ParseTD(blk, loc)
				return err
			default:
				return udferr.Corrupt("File Set Descriptor", fsdSection,
					desc.DescriptorName(t.ID)+" in the File Set Descriptor Sequence")
			}
		})
	return fsd, end, err
}

// readDirectory parses the directory recorded in the data of the entry e
// (file type 4, ECMA-167 4/14.6.6) by the rules of design 6.5.
//
// The data (embedded or in extents, at most 64 MiB, design 9) is a
// sequence of File Identifier Descriptors (4/8.6, 4/14.4) that may cross
// block boundaries. Each FID is verified with the Tag Location of the
// logical block that holds its first byte (4/7.2.8): the block of the
// ICB for embedded data, else the block in the partition of the data,
// which in the metadata partition is the metadata block (UDF 2.50 2.3.10
// NOTE). Its length is 38 + L_IU + L_FI padded to a multiple of 4
// (4/14.4.9), and it must fit in the data; its Descriptor CRC Length may
// be shorter than the descriptor but must not pass it (4/7.2.6, design
// 3.3 quirk 1). A zero byte where a FID would start, after at least one
// FID, ends the data only if every remaining byte is zero; anything else
// is a *CorruptError. At most 1048576 FIDs are read (design 9).
//
// FIDs with the Parent bit (4/14.4.3) and with the Deleted bit are not
// listed; the names of deleted FIDs, which may use Compression IDs 254
// and 255 (UDF 2.50 2.3.4.2), are not decoded. A live FID with those IDs
// is a *CorruptError (UDF 2.50 2.1.1). Hidden FIDs are listed (UDF 2.50
// 3.3.1.1.2). Names are OSTA CS0 (UDF 2.50 2.1.1) decoded to UTF-8 and
// translated when they are not valid io/fs names (cs0.FileName, UDF 2.50
// 4.2.2.1.5). Two live FIDs with the Directory bit naming the same ICB
// are a hard link to a directory, a *CorruptError (UDF 2.50 2.3.6.8). The
// ICB of the first parent FID that is not deleted is kept, for the
// caller to check against the directory it came from (ECMA-167 4/8.6).
// Two live entries with the same final name are a
// *CorruptError when their identifiers decode to the same Unicode name (UDF
// 2.50 2.3.4.6), else an *UnsupportedError: a recorded name equal to the
// name the translation made for another identifier is valid on the medium
// but cannot be listed twice in one io/fs directory (UDF 2.50 4.2.2.1). The Directory bit is recorded; the
// caller checks it against the file type of the entry it names.
func (s *space) readDirectory(e *entry) (*directory, error) {
	const dirSection = "ECMA-167 4/8.6"
	if e.fileType != fileTypeDirectory {
		return nil, &udferr.CorruptError{
			Structure: "directory", Section: "ECMA-167 4/14.6.6", Offset: s.blockOffset(e.addr),
			Reason: "file type " + strconv.Itoa(int(e.fileType)) + " is not a directory",
		}
	}
	if e.size > maxDirectoryData {
		return nil, &udferr.CorruptError{
			Structure: "directory", Section: dirSection, Offset: s.blockOffset(e.addr), Reason: "limit",
		}
	}
	data := make([]byte, e.size)
	if n, err := e.readAt(s.vol.rd.data, data, 0); err != nil && (n < len(data) || !errors.Is(err, io.EOF)) {
		return nil, err
	}
	d := &directory{byName: map[string]int{}}
	var recorded []string             // decoded identifiers of translated entries, by entry
	var idUnits [][]uint16            // identifier units, by entry
	subdirs := map[desc.LBAddr]bool{} // ICBs of the live FIDs with the Directory bit
	fids := 0
	// Mirror repair of the FID at byte rep.at: the blocks from the one
	// holding it up to byte rep.next were read again through the Metadata
	// Mirror File.
	rep := struct{ at, next int }{at: -1}
	// repair handles the FID at byte o that fails verification with err
	// (design 6.4): on a volume with the Duplicate Metadata Flag set it
	// reads the block holding byte o again through the Metadata Mirror File
	// (UDF 2.50 2.2.13) and reports whether to parse again; if the FID
	// still fails and its recorded length reaches past the blocks read so
	// far, it reads one more block, up to the largest FID. Other blocks
	// keep their Metadata File copy. The FID failing with every block it
	// can occupy read again is a *CorruptError at UDF 2.50 2.2.13 wrapping
	// err; without a mirror to read, err is returned.
	repair := func(o int, err error) (bool, error) {
		if rep.at != o {
			rep.at, rep.next = o, o&^(sectorSize-1)
		} else if rep.next >= min(len(data), o+fidExtent(data[o:])) {
			return false, &udferr.CorruptError{
				Structure: "File Identifier Descriptor", Section: "UDF 2.50 2.2.13", Offset: s.dataOffset(e, o),
				Reason: "directory byte " + strconv.Itoa(o) +
					" fails verification in the Metadata File and in the Metadata Mirror File",
				Err: err,
			}
		}
		end := min(len(data), rep.next+sectorSize)
		ok, merr := s.readMirror(e, data[rep.next:end], int64(rep.next))
		if merr != nil {
			return false, errors.Join(err, merr)
		}
		if !ok {
			return false, err
		}
		rep.next = end
		return true, nil
	}
	for o := 0; o < len(data); {
		at := s.dataOffset(e, o)
		if data[o] == 0 {
			again, err := repair(o, &udferr.CorruptError{
				Structure: "File Identifier Descriptor", Section: dirSection, Offset: at,
				Reason: "byte " + strconv.Itoa(o) + " of the directory data starts no File Identifier Descriptor" +
					" (ECMA-167 4/8.6: the Information Length holds only FIDs)",
			})
			if !again {
				return nil, err
			}
			continue
		}
		loc, ok := e.blockAt(int64(o))
		if !ok {
			return nil, &udferr.CorruptError{
				Structure: "File Identifier Descriptor", Section: "ECMA-167 4/7.2.8", Offset: at,
				Reason: "byte " + strconv.Itoa(o) + " of the directory data is not recorded",
			}
		}
		f, err := desc.ParseFID(data[o:], loc)
		if err != nil {
			again, err := repair(o, udferr.WithOffset(err, at))
			if !again {
				return nil, err
			}
			continue
		}
		fids++
		if fids > maxDirectoryEntries {
			return nil, &udferr.CorruptError{
				Structure: "File Identifier Descriptor", Section: dirSection, Offset: at, Reason: "limit",
			}
		}
		o += f.Size
		if f.Characteristics&(desc.FIDParent|desc.FIDDeleted) == desc.FIDParent && !d.hasParent {
			d.parent, d.hasParent = f.ICB.Location, true
		}
		if f.Characteristics&(desc.FIDParent|desc.FIDDeleted) != 0 {
			continue
		}
		bad := func(section, reason string) error {
			return &udferr.CorruptError{Structure: "File Identifier Descriptor", Section: section, Offset: at, Reason: reason}
		}
		if f.Characteristics&desc.FIDDirectory != 0 {
			if subdirs[f.ICB.Location] {
				return nil, bad("UDF 2.50 2.3.6.8", "a second FID with the Directory bit names the ICB at block "+
					strconv.FormatUint(uint64(f.ICB.Location.Block), 10)+": a hard link to a directory")
			}
			subdirs[f.ICB.Location] = true
		}
		_, id, err := cs0.Units(f.Identifier)
		if err != nil {
			return nil, bad("UDF 2.50 2.1.1", "file identifier: "+err.Error())
		}
		if id == 254 || id == 255 {
			return nil, bad("UDF 2.50 2.1.1", "compression ID "+strconv.Itoa(int(id))+" in a FID without the Deleted bit")
		}
		name, translated, err := cs0.FileName(f.Identifier)
		if err != nil {
			return nil, bad("UDF 2.50 2.1.1", "file identifier: "+err.Error())
		}
		units, _, _ := cs0.Units(f.Identifier) // checked above
		if j, dup := d.byName[name]; dup {
			if slices.Equal(units, idUnits[j]) {
				return nil, bad("UDF 2.50 2.3.4.6", "a second entry named "+strconv.Quote(name))
			}
			return nil, &UnsupportedError{Feature: "name collision after translation", Section: "UDF 2.50 4.2.2.1"}
		}
		d.byName[name] = len(d.entries)
		idUnits = append(idUnits, units)
		rec := ""
		if translated {
			rec, _ = cs0.Decode(f.Identifier) // Units succeeded, so Decode does
		}
		recorded = append(recorded, rec)
		d.entries = append(d.entries, dirent{
			name: name, translated: translated, icb: f.ICB,
			isDir:  f.Characteristics&desc.FIDDirectory != 0,
			hidden: f.Characteristics&desc.FIDHidden != 0,
		})
	}
	// byName holds the listed names, unique, and each owns its key: a
	// listed name always opens the entry listed under it. The decoded
	// identifier of a translated entry is not a name of the medium (it is
	// invalid for io/fs, or holds U+FFFD for an unpaired surrogate; UDF
	// 2.50 4.2.2.1), so it is added only when its key is free, so that
	// lookup of a name such as "a/b.txt" still finds the entry; the names
	// "", "." and ".." are never keys.
	for i, rec := range recorded {
		if rec == "" || rec == "." || rec == ".." {
			continue
		}
		if _, ok := d.byName[rec]; !ok {
			d.byName[rec] = i
		}
	}
	return d, nil
}

// fidExtent returns the length the FID at b[0] records, 38 + L_IU + L_FI
// padded to 4 bytes (ECMA-167 4/14.4.9), or 38 when b is shorter than its
// header.
func fidExtent(b []byte) int {
	if len(b) < 38 {
		return 38
	}
	return (38 + int(binary.LittleEndian.Uint16(b[36:])) + int(b[19]) + 3) &^ 3
}

// dataOffset returns the byte offset in the image of byte o of the data of
// e, the ICB block for embedded data, or -1 when it has none.
func (s *space) dataOffset(e *entry, o int) int64 {
	if e.raw.ICB.Form() == desc.FormEmbedded {
		return s.blockOffset(e.addr)
	}
	i := findExtent(e.ext, int64(o))
	if i == len(e.ext) || e.ext[i].pos < 0 {
		return -1
	}
	return e.ext[i].pos + int64(o) - e.ext[i].off
}
