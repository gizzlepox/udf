package skelgen

import (
	"errors"
	"io"

	"github.com/gizzlepox/udf/internal/skel"
)

// Stamp rule of the generated skeletons (design 11.1).
const (
	Stride = 256
	Edge   = 32
)

// Options tune Build. Zero values pick the defaults.
type Options struct {
	MaxFollow int // sectors stored after a FID chain start; default 64
	ChunkSize int // bytes read at once; default 8 MiB
	// Progress, if set, is called after each chunk with the bytes done.
	Progress func(done, total int64)
}

// Stats counts the sectors of each class and the descriptor tags stored,
// by tag identifier.
type Stats struct {
	Stored, Stamped, Zero uint64
	Descriptors           map[uint16]int
}

// Build reads the image of the given size once, in order, and returns its
// skeleton: structure sectors stored, other non-zero sectors stamped, the
// rest zero.
func Build(r io.ReaderAt, size int64, opt Options) (*skel.Image, Stats, error) {
	if opt.MaxFollow <= 0 {
		opt.MaxFollow = 64
	}
	if opt.ChunkSize <= 0 {
		opt.ChunkSize = 8 << 20
	}
	chunk := max(opt.ChunkSize/skel.SectorSize, 1)
	if size < 0 {
		return nil, Stats{}, errors.New("skelgen: negative size")
	}
	im := &skel.Image{Size: size, Stored: map[uint64][]byte{}, Stride: Stride, Edge: Edge}
	st := Stats{Descriptors: map[uint16]int{}}
	c := &classifier{maxFollow: opt.MaxFollow, tags: st.Descriptors}
	sectors := uint64(size+skel.SectorSize-1) / skel.SectorSize
	// One extra sector of look-ahead for FID headers crossing a sector end.
	buf := make([]byte, (chunk+1)*skel.SectorSize)
	for first := uint64(0); first < sectors; first += uint64(chunk) {
		n := min(uint64(chunk)+1, sectors-first)
		b := buf[:n*skel.SectorSize]
		clear(b)
		off := int64(first) * skel.SectorSize
		want := min(int64(len(b)), size-off)
		if _, err := r.ReadAt(b[:want], off); err != nil && !errors.Is(err, io.EOF) {
			return nil, Stats{}, err
		}
		for i := range min(uint64(chunk), n) {
			s := first + i
			sec := b[i*skel.SectorSize : (i+1)*skel.SectorSize]
			var following []byte
			if i+1 < n {
				following = b[(i+1)*skel.SectorSize : (i+2)*skel.SectorSize]
			}
			switch c.next(s, sec, following) {
			case Zero:
				st.Zero++
			case Stored:
				st.Stored++
				im.Stored[s] = append([]byte(nil), sec...)
			case Stamp:
				st.Stamped++
				if k := len(im.Stamps); k > 0 && im.Stamps[k-1].Start+im.Stamps[k-1].Count == s {
					im.Stamps[k-1].Count++
				} else {
					im.Stamps = append(im.Stamps, skel.Run{Start: s, Count: 1})
				}
			}
		}
		if opt.Progress != nil {
			opt.Progress(min(off+int64(chunk)*skel.SectorSize, size), size)
		}
	}
	return im, st, nil
}
