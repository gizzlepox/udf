package skel

import "slices"

// Range is the byte range [Off, Off+Len).
type Range struct{ Off, Len int64 }

const (
	windowHead   = 64 << 20
	windowGiB    = 1 << 30
	windowAround = 1 << 20
)

// Windows returns the sampled ranges of a file of the given size: the first
// 64 MiB, 1 MiB on either side of every multiple of 1 GiB below size, and the
// last MiB; clipped to the file, sorted and merged. Hashes over these ranges
// stand in for a full hash of files too large to read in every test run.
func Windows(size int64) []Range {
	if size <= 0 {
		return nil
	}
	type span struct{ lo, hi int64 }
	spans := []span{{0, windowHead}}
	for k := int64(1); k*windowGiB < size; k++ {
		spans = append(spans, span{k*windowGiB - windowAround, k*windowGiB + windowAround})
	}
	spans = append(spans, span{size - windowAround, size})
	for i := range spans {
		spans[i].lo = max(spans[i].lo, 0)
		spans[i].hi = min(spans[i].hi, size)
	}
	slices.SortFunc(spans, func(a, b span) int {
		switch {
		case a.lo < b.lo:
			return -1
		case a.lo > b.lo:
			return 1
		}
		return 0
	})
	var out []Range
	cur := spans[0]
	for _, s := range spans[1:] {
		if s.lo <= cur.hi {
			cur.hi = max(cur.hi, s.hi)
			continue
		}
		out = append(out, Range{cur.lo, cur.hi - cur.lo})
		cur = s
	}
	return append(out, Range{cur.lo, cur.hi - cur.lo})
}
