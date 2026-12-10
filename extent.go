package udf

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strconv"

	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// extent is one piece of the data space of a file (ECMA-167 4/12, 4/8.8.2):
// length bytes from byte off of the file, recorded from byte pos of the
// image, or reading as zeros when pos is -1 (an extent not recorded,
// 4/14.14.1.1, UDF 2.50 5.4, or a run of the Metadata File that is not
// allocated, UDF 2.50 2.2.13). block is the logical block, within the partition the
// extent is in, of the byte at off: the Tag Location of a descriptor
// recorded there (4/7.2.8), which in the metadata partition is the
// metadata block (UDF 2.50 2.3.10 NOTE); it is 0 when pos is -1.
type extent struct {
	off    int64 // file offset
	length int64
	pos    int64 // absolute byte offset in the image; -1 reads as zeros
	block  uint32
}

// findExtent returns the index of the extent holding byte off of the file,
// or len(ext) when off is beyond the extents (binary search, design 10.2).
func findExtent(ext []extent, off int64) int {
	return sort.Search(len(ext), func(i int) bool { return ext[i].off+ext[i].length > off })
}

// blockAt returns the logical block that holds byte off of the data of e,
// the Tag Location of a descriptor that starts there (ECMA-167 4/7.2.8):
// the ICB block for embedded data (4/14.6.8 form 3), else the block of
// the extent piece. ok is false for an offset outside the data or in an
// extent that is not recorded.
func (e *entry) blockAt(off int64) (block uint32, ok bool) {
	if off < 0 || off >= e.size {
		return 0, false
	}
	if e.raw.ICB.Form() == desc.FormEmbedded {
		return e.addr.Block, true
	}
	i := findExtent(e.ext, off)
	if i == len(e.ext) || e.ext[i].pos < 0 {
		return 0, false
	}
	x := e.ext[i]
	return x.block + uint32((off-x.off)/sectorSize), true
}

// readAt reads len(p) bytes of the data of e from byte off with the
// semantics of io.ReaderAt over the reader r of the image: n < len(p) only
// with io.EOF, which is returned when off+len(p) exceeds the size; off ==
// size gives 0, io.EOF; a negative off is an error matching fs.ErrInvalid.
// The extent holding off is found by binary search; each extent piece is
// one r.ReadAt, and pieces not recorded are zero filled (ECMA-167 4/12;
// UDF 2.50 5.4). The data of a real-time file (type 249) is not read: UDF
// 2.50 2.3.5.2.1 forbids access without its special commands
// (*UnsupportedError). A read that r ends early, with or without an
// error, is a *CorruptError with Err io.ErrUnexpectedEOF: the image ends
// before the volume space it records (ECMA-167 3/8.7, a truncated image,
// design 6.2); other reader errors are returned wrapped and do not match
// ErrCorrupt.
func (e *entry) readAt(r io.ReaderAt, p []byte, off int64) (int, error) {
	if e.fileType == fileTypeRealTime {
		return 0, &UnsupportedError{Feature: "real-time file data", Section: "UDF 2.50 2.3.5.2.1"}
	}
	if off < 0 {
		return 0, fmt.Errorf("udf: read at negative offset %d: %w", off, fs.ErrInvalid)
	}
	if off >= e.size {
		return 0, io.EOF
	}
	want := len(p)
	if rest := e.size - off; int64(len(p)) > rest {
		p = p[:rest]
	}
	n, err := e.read(r, p, off)
	if err != nil {
		return n, err
	}
	if n < want {
		return n, io.EOF
	}
	return n, nil
}

// read fills p, which lies inside the data of e, from byte off.
func (e *entry) read(r io.ReaderAt, p []byte, off int64) (int, error) {
	if e.raw.ICB.Form() == desc.FormEmbedded {
		return copy(p, e.embedded[off:]), nil
	}
	n := 0
	for i := findExtent(e.ext, off); n < len(p); i++ {
		if i == len(e.ext) { // readEntry keeps the extent holding byte size-1, so this never happens
			return n, udferr.Corrupt("file data", "ECMA-167 4/14.9.10", "the extents end before the information length")
		}
		x := e.ext[i]
		in := off + int64(n) - x.off
		q := p[n : n+int(min(int64(len(p)-n), x.length-in))]
		if x.pos < 0 {
			clear(q)
			n += len(q)
			continue
		}
		got, err := r.ReadAt(q, x.pos+in)
		n += got
		if got < len(q) {
			return n, dataError(err, x.pos+in+int64(got), got, len(q))
		}
	}
	return n, nil
}

// dataError is the error of a read of want bytes of file data that r
// ended after got bytes, at byte pos of the image.
func dataError(err error, pos int64, got, want int) error {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &udferr.CorruptError{
			Structure: "file data", Section: "ECMA-167 3/8.7", Offset: pos,
			Reason: "short read of " + strconv.Itoa(got) + " of " + strconv.Itoa(want) +
				" bytes: the image ends before the volume space (truncated image)",
			Err: io.ErrUnexpectedEOF,
		}
	}
	return fmt.Errorf("udf: read at %d: %w", pos, err)
}
