package udf

import (
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/gizzlepox/udf/internal/udferr"
)

// sectorSize is the logical sector size (ECMA-167 3/8.1.2) the package
// reads: 2048 bytes, the sector size of DVD and BD media. UDF makes the
// logical block size equal to it (UDF 2.50 2.2.4.2).
const sectorSize = 2048

// reader reads whole logical sectors of an image. sectors counts the
// complete sectors in size bytes; a partial trailing sector is not part of
// the volume space. data is the image up to the end of its last whole
// sector, the reader of file and directory data (a read past it ends
// early, which entry.readAt reports as a truncated image).
type reader struct {
	r       io.ReaderAt
	data    io.ReaderAt
	size    int64
	sectors uint64
}

// newReader returns a reader over the first size bytes of r.
func newReader(r io.ReaderAt, size int64) (*reader, error) {
	if size < 0 {
		return nil, errors.New("udf: negative image size " + strconv.FormatInt(size, 10))
	}
	sectors := uint64(size) / sectorSize
	return &reader{r: r, data: io.NewSectionReader(r, 0, offsetOf(sectors)), size: size, sectors: sectors}, nil
}

// readSectors reads count sectors from sector n into a new slice. A read
// beyond the image, or a reader that ends before the size the caller
// declared, yields a *CorruptError for the structure what at the clause
// section with Err io.ErrUnexpectedEOF. Any other error of the reader is
// returned wrapped and does not match ErrCorrupt.
func (r *reader) readSectors(n uint64, count int, what, section string) ([]byte, error) {
	count = max(count, 0)
	off := offsetOf(n)
	if n > r.sectors || uint64(count) > r.sectors-n {
		return nil, &udferr.CorruptError{
			Structure: what, Section: section, Offset: off,
			Reason: strconv.Itoa(count) + " sectors from sector " + strconv.FormatUint(n, 10) +
				" exceed the image of " + strconv.FormatUint(r.sectors, 10) + " sectors",
			Err: io.ErrUnexpectedEOF,
		}
	}
	b := make([]byte, count*sectorSize)
	got, err := r.r.ReadAt(b, off)
	if got == len(b) {
		return b, nil // io.ReaderAt may return io.EOF with a full read that ends at the end
	}
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, &udferr.CorruptError{
			Structure: what, Section: section, Offset: off,
			Reason: "short read of " + strconv.Itoa(got) + " of " + strconv.Itoa(len(b)) + " bytes",
			Err:    io.ErrUnexpectedEOF,
		}
	}
	return nil, fmt.Errorf("udf: read at %d: %w", off, err)
}

// offsetOf returns the byte offset of sector n, or -1 if it does not fit an
// int64.
func offsetOf(n uint64) int64 {
	if n > math.MaxInt64/sectorSize {
		return -1
	}
	return int64(n) * sectorSize
}
