// Package udf reads Universal Disk Format volumes, the file system of DVD
// and Blu-ray discs, from disc images.
//
// The package is read-only: it never writes to an image. It opens an image
// through an [io.ReaderAt] and presents it as an [io/fs.FS]. Every structure
// is parsed and verified as written in ECMA-167 3rd edition (June 1997) and
// the UDF specification ECMA TR/112 (UDF revisions 1.02 to 2.60). The
// standards are listed in docs/references.md.
//
// # Supported volumes
//
// UDF revisions 1.02, 1.50, 2.00, 2.01, 2.50 and 2.60 are accepted, with the
// restrictions of the design: partitions of Type 1 (physical) and the UDF
// Metadata Partition are supported, virtual and sparable partitions are not.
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
