package udf

// Limits for hostile images (docs/design.md section 9). Exceeding one is a
// CorruptError with Reason "limit".
const (
	maxVRSSectors         = 64       // real discs use 3 to 5 sectors of volume recognition
	maxVDPs               = 64       // Volume Descriptor Pointer chains (ECMA-167 3/10.3) are short
	maxVDSDescriptors     = 4096     // descriptors read per volume descriptor sequence
	maxLVIDExtents        = 64       // Logical Volume Integrity Descriptor extents followed
	maxFSDExtents         = 64       // File Set Descriptor extents followed
	maxFileSetDescriptors = 256      // File Set Descriptors read
	maxStrategy4096Hops   = 1024     // indirect entries followed under ICB strategy 4096
	maxAEDsPerFile        = 65536    // Allocation Extent Descriptors followed per file
	maxAllocDescriptors   = 1048576  // 2^20 descriptors of up to 1 GiB each exceed any disc
	maxExtents            = 1048576  // extents per file; a descriptor in the metadata partition splits at Metadata File runs
	maxDirectoryData      = 64 << 20 // bytes of directory data read per directory
	maxDirectoryEntries   = 1048576  // entries parsed per directory
	maxSymlinkHops        = 40       // symlinks followed per lookup, as Linux
	maxPathComponents     = 4096     // path components resolved per lookup
	blockCacheBlocks      = 1024     // block cache size, 2 MiB of 2 KiB blocks, bounded memory
	dirCacheEntries       = 256      // parsed directory cache, bounded memory
	dirCacheBytes         = 12 << 20 // parsed directory cache weight budget (directoryWeight), bounded memory
	entryCacheEntries     = 4096     // parsed entry cache, bounded memory
	entryCacheBytes       = 20 << 20 // parsed entry cache weight budget (entryWeight), bounded memory
	dirParentEntries      = 65536    // directory parent map (design 6.5), bounded memory
)

// Approximate bytes of cached values (design 9), at least the sizes on
// 64-bit platforms (TestCacheWeights_CoverSizes): a dirent and an extent
// with their slice slot, a name index slot of a map[string]int at its
// lowest load, and the fixed share of an entry or a directory with its
// cache node and key map slot.
const (
	direntWeight    = 48
	extentWeight    = 32
	nameIndexWeight = 64
	entryBaseWeight = 512
	dirBaseWeight   = 256
)
