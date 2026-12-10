package udf

// surveyImage holds the facts that docs/design.md sections 3.1 and 3.2
// record for the disc a skeleton fixture was cut from. They come from the
// survey reader and the LVID written by the authoring tool, not from this
// package.
type surveyImage struct {
	row        int    // row number in design 3.2
	volumeID   string // PVD Volume Identifier
	writer     string
	bytes      int64  // image size
	files      uint32 // LVID Number of Files (UDF 2.50 2.2.6.4)
	dirs       uint32 // LVID Number of Directories, root included
	largest    int64  // largest file in bytes
	largestADs int    // allocation descriptors of the largest file
	over1GiB   int    // files larger than 1 GiB
	revision   uint16 // LVD domain revision and LVID minimum read revision (3.1)
	bridge     bool   // CD001 before the extended area (3.1)
	metadata   bool   // Type 1 map plus Type 2 Metadata Partition Map (3.1)
	partStart  uint32 // Partition Starting Location (3.1)
	mainVDS    uint32 // first sector of the Main VDS (3.1)
	anchorN256 bool   // an anchor at N minus 256 besides 256 and N (3.1)
	// partLength is the Partition Length (ECMA-167 3/10.5.9) recorded in
	// the fixture's Partition Descriptor. Design 3.2 does not list it; it
	// was read from the fixture with a throwaway script independent of this
	// package when this table was written.
	partLength uint32
}

// survey maps each fixture of fixtureNames to its disc (design 11.1:
// dvd102_apple is image 5, dvd102_vso image 3, bd250_imgburn image 13,
// bd250_winiso image 12).
var survey = map[string]surveyImage{
	"dvd102_apple": {
		row: 5, volumeID: "DIE_ZERTANZTEN_SCHUHE", writer: "DVD, Apple",
		bytes: 2439249920, files: 16, dirs: 3,
		largest: 1073565696, largestADs: 1, over1GiB: 0,
		revision: 0x0102, bridge: true, metadata: false,
		partStart: 262, mainVDS: 32, anchorN256: false,
		partLength: 1190777,
	},
	"dvd102_vso": {
		row: 3, volumeID: "DIE_GAENSEHIRTIN_AM_BRUNNEN", writer: "DVD, VSO",
		bytes: 3213328384, files: 14, dirs: 3,
		largest: 1073739776, largestADs: 1, over1GiB: 0,
		revision: 0x0102, bridge: true, metadata: false,
		partStart: 262, mainVDS: 32, anchorN256: true,
		partLength: 1568479,
	},
	"bd250_imgburn": {
		row: 13, volumeID: "6423327_Rotkaeppchen_DEFA_BD", writer: "BD, ImgBurn 2.5.8.0",
		bytes: 22691840000, files: 124, dirs: 19,
		largest: 17884833792, largestADs: 17, over1GiB: 2,
		revision: 0x0250, bridge: false, metadata: true,
		partStart: 288, mainVDS: 32, anchorN256: false,
		partLength: 11079680,
	},
	"bd250_winiso": {
		row: 12, volumeID: "Koenig Drosselbart", writer: "BD, ZJMedia winiso",
		bytes: 12087857152, files: 101, dirs: 18,
		largest: 10710214656, largestADs: 10, over1GiB: 1,
		revision: 0x0250, bridge: false, metadata: true,
		partStart: 257, mainVDS: 64, anchorN256: true,
		partLength: 5901760,
	},
}
