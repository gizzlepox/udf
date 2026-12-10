// Package skel reads and writes skeleton images: a logical disc image of the
// original size in which only the structure sectors are kept, file content is
// replaced by sector stamps and everything else reads as zeros. The format
// holds no content of the disc it came from.
package skel

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
)

// SectorSize is the logical sector size of a skeleton.
const SectorSize = 2048

const magic = "UDFSKEL1"

// Run is a run of Count consecutive sectors from sector Start.
type Run struct{ Start, Count uint64 }

// Stamp rule recorded in the header: every sector of a stamp run is stamped
// (stride 1, no edges). Other values are rejected; the fields stay in the
// format so that a sampled rule could be added later.
const (
	stride = 1
	edge   = 0
)

// Image is a skeleton. Sector s reads as Stored[s] if present; otherwise as
// Stamp(s) if it lies in a run of Stamps; otherwise as zeros. Stamps are
// sorted, do not overlap and hold no stored sector.
type Image struct {
	Size   int64
	Stored map[uint64][]byte
	Stamps []Run
}

// Load reads the skeleton file at path.
func Load(path string) (*Image, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the caller names the fixture to load
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// Read decodes a gzip compressed skeleton.
func Read(r io.Reader) (*Image, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("skel: %w", err)
	}
	br := bufio.NewReader(zr)
	im, err := decode(br)
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("skel: %w", err)
	}
	return im, nil
}

func decode(r io.Reader) (*Image, error) {
	var hdr [8 + 8 + 4 + 4 + 4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if string(hdr[:8]) != magic {
		return nil, errors.New("bad magic")
	}
	size := binary.LittleEndian.Uint64(hdr[8:])
	if size > 1<<62 {
		return nil, errors.New("image size out of range")
	}
	if ss := binary.LittleEndian.Uint32(hdr[16:]); ss != SectorSize {
		return nil, fmt.Errorf("sector size %d, want %d", ss, SectorSize)
	}
	if st, e := binary.LittleEndian.Uint32(hdr[20:]), binary.LittleEndian.Uint32(hdr[24:]); st != stride || e != edge {
		return nil, fmt.Errorf("stamp rule stride %d edge %d, want %d and %d", st, e, stride, edge)
	}
	im := &Image{Size: int64(size), Stored: map[uint64][]byte{}}
	sectors := (size + SectorSize - 1) / SectorSize
	var u32 [4]byte
	readU32 := func() (uint32, error) {
		_, err := io.ReadFull(r, u32[:])
		return binary.LittleEndian.Uint32(u32[:]), err
	}
	runs, err := readU32()
	if err != nil {
		return nil, err
	}
	var end uint64
	for range runs {
		var h [12]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, err
		}
		start, count := binary.LittleEndian.Uint64(h[:]), uint64(binary.LittleEndian.Uint32(h[8:]))
		if start > sectors || count > sectors-start {
			return nil, errors.New("stored run outside the image")
		}
		if count == 0 || start < end {
			return nil, errors.New("stored runs empty, unsorted or overlapping")
		}
		end = start + count
		for i := range count {
			b := make([]byte, SectorSize)
			if _, err := io.ReadFull(r, b); err != nil {
				return nil, err
			}
			im.Stored[start+i] = b
		}
	}
	n, err := readU32()
	if err != nil {
		return nil, err
	}
	end = 0
	for range n {
		var h [16]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, err
		}
		run := Run{binary.LittleEndian.Uint64(h[:]), binary.LittleEndian.Uint64(h[8:])}
		if run.Start > sectors || run.Count > sectors-run.Start {
			return nil, errors.New("stamp run outside the image")
		}
		if run.Count == 0 || run.Start < end {
			return nil, errors.New("stamp runs empty, unsorted or overlapping")
		}
		end = run.Start + run.Count
		for s := range im.Stored {
			if s >= run.Start && s < end {
				return nil, fmt.Errorf("stamp run %+v holds stored sector %d", run, s)
			}
		}
		im.Stamps = append(im.Stamps, run)
	}
	if _, err := r.Read(u32[:1]); err != io.EOF {
		return nil, errors.New("trailing data")
	}
	return im, nil
}

// Write encodes the skeleton as gzip. The output depends only on the image.
func (im *Image) Write(w io.Writer) error {
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(zw)
	// bufio.Writer keeps the first error and Flush reports it.
	put := func(b []byte) { _, _ = bw.Write(b) }
	var hdr [28]byte
	copy(hdr[:], magic)
	binary.LittleEndian.PutUint64(hdr[8:], uint64(im.Size))
	binary.LittleEndian.PutUint32(hdr[16:], SectorSize)
	binary.LittleEndian.PutUint32(hdr[20:], stride)
	binary.LittleEndian.PutUint32(hdr[24:], edge)
	put(hdr[:])

	keys := make([]uint64, 0, len(im.Stored))
	for s := range im.Stored {
		keys = append(keys, s)
	}
	slices.Sort(keys)
	var runs []Run
	for _, s := range keys {
		if n := len(runs); n > 0 && runs[n-1].Start+runs[n-1].Count == s && runs[n-1].Count < 1<<31 {
			runs[n-1].Count++
			continue
		}
		runs = append(runs, Run{s, 1})
	}
	var buf [16]byte
	binary.LittleEndian.PutUint32(buf[:], uint32(len(runs)))
	put(buf[:4])
	for _, r := range runs {
		binary.LittleEndian.PutUint64(buf[:], r.Start)
		binary.LittleEndian.PutUint32(buf[8:], uint32(r.Count))
		put(buf[:12])
		for i := range r.Count {
			put(im.Stored[r.Start+i])
		}
	}
	binary.LittleEndian.PutUint32(buf[:], uint32(len(im.Stamps)))
	put(buf[:4])
	for _, r := range im.Stamps {
		binary.LittleEndian.PutUint64(buf[:], r.Start)
		binary.LittleEndian.PutUint64(buf[8:], r.Count)
		put(buf[:16])
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	return zw.Close()
}

// run returns the stamp run containing sector s.
func (im *Image) run(s uint64) (Run, bool) {
	i := sort.Search(len(im.Stamps), func(i int) bool { return im.Stamps[i].Start+im.Stamps[i].Count > s })
	if i < len(im.Stamps) && im.Stamps[i].Start <= s {
		return im.Stamps[i], true
	}
	return Run{}, false
}

// Stamped reports whether sector s reads as Stamp(s), that is whether it
// lies in a stamp run.
func (im *Image) Stamped(s uint64) bool {
	_, ok := im.run(s)
	return ok
}

// sectorBytes writes the logical content of sector s into dst.
func (im *Image) sectorBytes(s uint64, dst []byte) {
	switch {
	case im.Stored[s] != nil:
		copy(dst, im.Stored[s])
	case im.Stamped(s):
		Stamp(s, dst)
	default:
		clear(dst)
	}
}

// ReadAt implements io.ReaderAt over the logical image.
func (im *Image) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("skel: negative offset")
	}
	if off >= im.Size {
		return 0, io.EOF
	}
	want := len(p)
	if int64(want) > im.Size-off {
		p = p[:im.Size-off]
	}
	var sec [SectorSize]byte
	n := 0
	for n < len(p) {
		s := uint64(off+int64(n)) / SectorSize
		in := int(uint64(off+int64(n)) % SectorSize)
		im.sectorBytes(s, sec[:])
		n += copy(p[n:], sec[in:])
	}
	if n < want {
		return n, io.EOF
	}
	return n, nil
}

// Materialize writes the stored and stamped sectors into f and sets its size
// to Size, leaving everything else a hole.
func (im *Image) Materialize(f *os.File) error {
	if err := f.Truncate(im.Size); err != nil {
		return err
	}
	last := uint64(im.Size+SectorSize-1) / SectorSize
	put := func(s uint64) error {
		if s >= last {
			return nil
		}
		var b [SectorSize]byte
		im.sectorBytes(s, b[:])
		_, err := f.WriteAt(b[:], int64(s)*SectorSize)
		return err
	}
	for s := range im.Stored {
		if err := put(s); err != nil {
			return err
		}
	}
	// Stamp runs are written in pieces of up to 256 sectors.
	buf := make([]byte, 256*SectorSize)
	for _, r := range im.Stamps {
		for s := r.Start; s < r.Start+r.Count && s < last; {
			n := min(r.Start+r.Count, last, s+256) - s
			for i := range n {
				Stamp(s+i, buf[i*SectorSize:])
			}
			if _, err := f.WriteAt(buf[:n*SectorSize], int64(s)*SectorSize); err != nil {
				return err
			}
			s += n
		}
	}
	// A partial last sector was written whole; cut it back.
	return f.Truncate(im.Size)
}
