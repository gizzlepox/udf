// Package udf reads Universal Disk Format volumes, the file system of DVD
// and Blu-ray discs, from disc images.
//
// The package is read-only: it never writes to an image. It opens an image
// through an [io.ReaderAt] and presents it as an [io/fs.FS]. Every structure
// is parsed and verified as written in ECMA-167 3rd edition (June 1997) and
// the UDF specification ECMA TR/112 (UDF revisions 1.02 to 2.60). The
// standards are listed in docs/references.md.
//
// # Usage
//
// [Open] reads the volume structure and returns an [*FS], the default file
// set of the volume. It implements [io/fs.FS], [io/fs.ReadDirFS],
// [io/fs.StatFS], [io/fs.ReadFileFS] and [io/fs.ReadLinkFS], so the
// functions of [io/fs] work on it:
//
//	img, err := os.Open("disc.iso")
//	if err != nil {
//		return err
//	}
//	defer img.Close()
//	st, err := img.Stat()
//	if err != nil {
//		return err
//	}
//	fsys, err := udf.Open(img, st.Size())
//	if err != nil {
//		return err
//	}
//	err = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
//		if err != nil {
//			return err
//		}
//		fmt.Println(path)
//		return nil
//	})
//
// [FS.OpenFile] returns a [*File], whose ReadAt reads any part of a file of
// any size and is safe for concurrent use; Read, Seek and WriteTo read it
// sequentially. [FS.VolumeInfo] describes the volume.
//
// Paths follow [io/fs]: unrooted, slash separated and case-sensitive. A
// name recorded on the disc that is no valid path element (it contains a
// slash, for example) is listed under the name UDF 2.50 4.2.2.1.5
// translates it to. Hidden files are listed (UDF 2.50 3.3.1.1.2).
// Symbolic links are followed inside the volume by Open, Stat, ReadDir and
// ReadFile, and reported as links by Lstat, ReadLink and directory
// listings. Modes map the permissions of ECMA-167 4/14.9.5 and the file
// types of 4/14.6.6; times are in UTC.
//
// # Supported volumes
//
// UDF revisions 1.02, 1.50, 2.00, 2.01, 2.50 and 2.60 are accepted, with the
// restrictions of the design: partitions of Type 1 (physical) and the UDF
// Metadata Partition are supported; virtual and sparable partitions are not.
// Real-time file data is unsupported unless [ReadRealTimeFiles] is passed to
// [Open].
//
// # Errors
//
// A volume that breaks a rule of the standards yields a [*CorruptError],
// which matches [ErrCorrupt] and names the clause it enforces. An image that
// is no UDF volume yields [ErrNotUDF]. A feature that is deliberately not
// implemented yields an [*UnsupportedError], which matches
// [errors.ErrUnsupported]. Read errors of the underlying reader other than
// end of file are returned wrapped and are not [ErrCorrupt].
//
// # Concurrency
//
// An opened volume is safe for concurrent use by multiple goroutines when
// the underlying [io.ReaderAt] is, as the interface requires.
package udf
