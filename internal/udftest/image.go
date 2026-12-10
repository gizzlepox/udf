// Package udftest builds small UDF images in memory for tests. It has its own
// little-endian encoder written from the field tables of ECMA-167 3rd edition
// and UDF 2.50 and shares no code with the decoders of the module (it only
// uses internal/crc, which is pinned by the test vector of ECMA-167 3/7.2.6),
// so a built image is a second opinion on the standard, checked against
// 7-Zip in its own tests.
package udftest

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"sort"

	"github.com/gizzlepox/udf/internal/crc"
)

// SectorSize is the logical sector and logical block size of every built
// image (UDF 2.50 2.2.4.2).
const SectorSize = 2048

var le = binary.LittleEndian

// lazyRange is a run of sectors whose bytes are computed on demand (file data
// from a File Pattern), so large files cost no memory.
type lazyRange struct {
	start, count uint64
	fill         func(sector uint64, b []byte) // b is one zeroed sector
}

// Image is an in-memory image addressed by 2048-byte sectors; unset sectors
// read as zero. Stored sectors take precedence over computed ones.
type Image struct {
	sectors map[uint64][]byte
	lazy    []lazyRange // sorted by start, not overlapping
	size    int64
}

// NewImage returns an image of the given number of zero sectors.
func NewImage(sectors uint64) *Image {
	return &Image{sectors: map[uint64][]byte{}, size: int64(sectors) * SectorSize}
}

// Size returns the image size in bytes.
func (im *Image) Size() int64 { return im.size }

// readSector fills b (one sector, zeroed by the caller) with sector n.
func (im *Image) readSector(n uint64, b []byte) {
	if n >= uint64(im.size/SectorSize) {
		return
	}
	if s, ok := im.sectors[n]; ok {
		copy(b, s)
		return
	}
	i := sort.Search(len(im.lazy), func(i int) bool { return im.lazy[i].start+im.lazy[i].count > n })
	if i < len(im.lazy) && im.lazy[i].start <= n {
		im.lazy[i].fill(n, b)
	}
}

// ReadAt implements io.ReaderAt: a read that reaches past the end returns
// the bytes before the end and io.EOF.
func (im *Image) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("udftest: negative offset")
	}
	if off >= im.size {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > im.size-off {
		n = int(im.size - off)
	}
	buf := make([]byte, SectorSize)
	for done := 0; done < n; {
		pos := off + int64(done)
		clear(buf)
		im.readSector(uint64(pos/SectorSize), buf)
		done += copy(p[done:n], buf[pos%SectorSize:])
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Sector returns a copy of sector n (zeros beyond the end).
func (im *Image) Sector(n uint64) []byte {
	b := make([]byte, SectorSize)
	im.readSector(n, b)
	return b
}

// SetSector stores b (at most one sector, zero padded) as sector n, growing
// the image if n is beyond its end.
func (im *Image) SetSector(n uint64, b []byte) {
	s := make([]byte, SectorSize)
	copy(s, b)
	im.sectors[n] = s
	if end := int64(n+1) * SectorSize; end > im.size {
		im.size = end
	}
}

// Patch overwrites the bytes at byte offset off of sector; off may exceed
// the sector, and the write continues into the following sectors.
func (im *Image) Patch(sector uint64, off int, b []byte) {
	pos := int64(sector)*SectorSize + int64(off)
	for len(b) > 0 {
		n := uint64(pos / SectorSize)
		s := im.Sector(n)
		k := copy(s[pos%SectorSize:], b)
		im.SetSector(n, s)
		b = b[k:]
		pos += int64(k)
	}
}

// Retag recomputes the Descriptor CRC and the Tag Checksum of the descriptor
// at byte offset off of sector over its recorded Descriptor CRC Length
// (ECMA-167 3/7.2.3, 3/7.2.6). The other tag fields are kept.
func (im *Image) Retag(sector uint64, off int) {
	pos := int64(sector)*SectorSize + int64(off)
	tag := make([]byte, tagSize)
	_, _ = im.ReadAt(tag, pos)
	body := make([]byte, int(le.Uint16(tag[10:])))
	_, _ = im.ReadAt(body, pos+tagSize)
	le.PutUint16(tag[8:], crc.Checksum(body))
	tag[4] = tagChecksum(tag)
	im.Patch(sector, off, tag)
}

// Truncate cuts the image to the given number of sectors.
func (im *Image) Truncate(sectors uint64) {
	im.size = int64(sectors) * SectorSize
	for n := range im.sectors {
		if n >= sectors {
			delete(im.sectors, n)
		}
	}
	kept := im.lazy[:0]
	for _, r := range im.lazy {
		if r.start >= sectors {
			continue
		}
		r.count = min(r.count, sectors-r.start)
		kept = append(kept, r)
	}
	im.lazy = kept
}

// addLazy registers sectors [start, start+count) as computed by fill.
func (im *Image) addLazy(start, count uint64, fill func(sector uint64, b []byte)) {
	im.lazy = append(im.lazy, lazyRange{start, count, fill})
	sort.Slice(im.lazy, func(i, j int) bool { return im.lazy[i].start < im.lazy[j].start })
}

// WriteFile writes the image to path as a sparse file: only stored and
// computed sectors are written, the rest are holes.
func (im *Image) WriteFile(path string) error {
	f, err := os.Create(path) //nolint:gosec // G304: tests choose the output path
	if err != nil {
		return err
	}
	if err := im.writeTo(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (im *Image) writeTo(f *os.File) error {
	if err := f.Truncate(im.size); err != nil {
		return err
	}
	last := uint64(im.size / SectorSize)
	var ns []uint64
	for n := range im.sectors {
		if n < last {
			ns = append(ns, n)
		}
	}
	for _, r := range im.lazy {
		for n := r.start; n < r.start+r.count && n < last; n++ {
			if _, ok := im.sectors[n]; !ok {
				ns = append(ns, n)
			}
		}
	}
	slices.Sort(ns)
	buf := make([]byte, SectorSize)
	for _, n := range ns {
		clear(buf)
		im.readSector(n, buf)
		if _, err := f.WriteAt(buf, int64(n)*SectorSize); err != nil {
			return err
		}
	}
	return nil
}
