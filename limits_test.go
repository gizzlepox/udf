package udf

import "testing"

func TestLimits_MatchDesign(t *testing.T) {
	// Values of the table in docs/design.md section 9.
	tests := []struct {
		name      string
		got, want int
	}{
		{"maxVRSSectors", maxVRSSectors, 64},
		{"maxVDPs", maxVDPs, 64},
		{"maxVDSDescriptors", maxVDSDescriptors, 4096},
		{"maxLVIDExtents", maxLVIDExtents, 64},
		{"maxFSDExtents", maxFSDExtents, 64},
		{"maxFileSetDescriptors", maxFileSetDescriptors, 256},
		{"maxStrategy4096Hops", maxStrategy4096Hops, 1024},
		{"maxAEDsPerFile", maxAEDsPerFile, 65536},
		{"maxAllocDescriptors", maxAllocDescriptors, 1048576},
		{"maxExtents", maxExtents, 1048576},
		{"maxDirectoryData", maxDirectoryData, 64 << 20},
		{"maxDirectoryEntries", maxDirectoryEntries, 1048576},
		{"maxSymlinkHops", maxSymlinkHops, 40},
		{"maxPathComponents", maxPathComponents, 4096},
		{"blockCacheBlocks", blockCacheBlocks, 1024},
		{"dirCacheEntries", dirCacheEntries, 256},
		{"dirCacheBytes", dirCacheBytes, 12 << 20},
		{"entryCacheEntries", entryCacheEntries, 4096},
		{"entryCacheBytes", entryCacheBytes, 20 << 20},
		{"dirParentEntries", dirParentEntries, 65536},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s = %d, want %d", tt.name, tt.got, tt.want)
		}
	}
}
