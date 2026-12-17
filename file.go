package udf

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"sync/atomic"

	"github.com/gizzlepox/udf/internal/desc"
)

// File is an open file of an FS: fs.File, fs.ReadDirFile for directories,
// io.Reader, io.ReaderAt, io.Seeker and io.WriterTo for the data of other
// files (ECMA-167 4/8.8, 4/12; Part 5 record structure is not interpreted,
// UDF 2.50 2.4).
//
// ReadAt is safe for concurrent use and does not move the offset; Read,
// Seek, WriteTo and ReadDir share the offset and are not. Errors other than
// io.EOF are *fs.PathError values naming the path the file was opened by.
type File struct {
	fsys   *FS
	name   string // the path given to Open
	fi     fileInfo
	e      *entry
	closed atomic.Bool
	off    int64      // offset of Read, Seek and WriteTo
	dir    *directory // read by the first ReadDir
	dirPos int        // entries of dir returned so far
}

// writeToBuffer is the largest piece WriteTo reads at once.
const writeToBuffer = 1 << 20

// pathError wraps err for operation op on the file.
func (f *File) pathError(op string, err error) error {
	return &fs.PathError{Op: op, Path: f.name, Err: err}
}

// check returns the error of operation op when the file is closed or, for
// data operations (data true), a directory.
func (f *File) check(op string, data bool) error {
	if f.closed.Load() {
		return f.pathError(op, fs.ErrClosed)
	}
	if data && f.e.fileType == fileTypeDirectory {
		return f.pathError(op, errIsDir)
	}
	return nil
}

// Stat describes the file. Its name is the last element of the path it
// was opened by, "." for the root.
func (f *File) Stat() (fs.FileInfo, error) {
	if err := f.check("stat", false); err != nil {
		return nil, err
	}
	return f.fi, nil
}

// Read reads up to len(p) bytes from the offset and advances it. At the
// end of the data it returns 0, io.EOF. Reading a directory fails with an
// error matching fs.ErrInvalid; reading a real-time file (file type 249)
// with an *UnsupportedError (UDF 2.50 2.3.5.2.1) unless [ReadRealTimeFiles]
// was passed to [Open].
func (f *File) Read(p []byte) (int, error) {
	if err := f.check("read", true); err != nil {
		return 0, err
	}
	n, err := f.e.readAtWithOption(f.fsys.rd.data, p, f.off, f.fsys.readRealTime)
	f.off += int64(n)
	if err == io.EOF { //nolint:errorlint // readAt returns io.EOF itself, never wrapped
		if n > 0 {
			return n, nil
		}
		return 0, io.EOF
	}
	if err != nil {
		return n, f.pathError("read", err)
	}
	return n, nil
}

// ReadAt reads len(p) bytes from offset off with the semantics of
// io.ReaderAt: fewer bytes only with an error, io.EOF at the end of the
// data. It is safe for concurrent use. A negative offset is an error
// matching fs.ErrInvalid; data past the end of a truncated image an error
// matching ErrCorrupt and io.ErrUnexpectedEOF.
func (f *File) ReadAt(p []byte, off int64) (int, error) {
	if err := f.check("read", true); err != nil {
		return 0, err
	}
	n, err := f.e.readAtWithOption(f.fsys.rd.data, p, off, f.fsys.readRealTime)
	if err != nil && err != io.EOF { //nolint:errorlint // readAt returns io.EOF itself, never wrapped
		return n, f.pathError("read", err)
	}
	return n, err
}

// Seek sets the offset of Read and WriteTo by io.Seeker rules. An offset
// past the end is allowed (reads there give io.EOF); a negative result or
// an unknown whence is an error matching fs.ErrInvalid and keeps the
// offset. Directories cannot seek.
func (f *File) Seek(offset int64, whence int) (int64, error) {
	if err := f.check("seek", true); err != nil {
		return 0, err
	}
	var base int64
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		base = f.off
	case io.SeekEnd:
		base = f.e.size
	default:
		return 0, f.pathError("seek", fs.ErrInvalid)
	}
	if offset > 0 && base > math.MaxInt64-offset || base+offset < 0 {
		return 0, f.pathError("seek", fs.ErrInvalid)
	}
	f.off = base + offset
	return f.off, nil
}

// WriteTo writes the data from the offset to the end to w and advances
// the offset by what was written (io.WriterTo, used by io.Copy). An error
// of w is returned as it is.
func (f *File) WriteTo(w io.Writer) (int64, error) {
	if err := f.check("read", true); err != nil {
		return 0, err
	}
	if f.off >= f.e.size {
		return 0, nil
	}
	buf := make([]byte, min(f.e.size-f.off, writeToBuffer))
	var total int64
	for {
		n, err := f.e.readAtWithOption(f.fsys.rd.data, buf, f.off, f.fsys.readRealTime)
		if n > 0 {
			m, werr := w.Write(buf[:n])
			f.off += int64(m)
			total += int64(m)
			if werr != nil {
				return total, werr
			}
			if m < n {
				return total, io.ErrShortWrite
			}
		}
		if errors.Is(err, io.EOF) || err == nil && f.off >= f.e.size {
			return total, nil
		}
		if err != nil {
			return total, f.pathError("read", err)
		}
	}
}

// ReadDir lists the directory in the order of its File Identifier
// Descriptors (ECMA-167 4/8.6; design 7, decision 2), without the parent
// and deleted ones (4/14.4.3). With n > 0 it returns at most n entries and
// io.EOF once none remain; with n <= 0 all remaining entries and a nil
// error. Entries describe the files themselves: a symbolic link is listed
// as a link. When an entry cannot be read, the entries read before it are
// returned with the error. On a file other than a directory it fails with
// an error matching fs.ErrInvalid.
func (f *File) ReadDir(n int) ([]fs.DirEntry, error) {
	if err := f.check("readdir", false); err != nil {
		return nil, err
	}
	if f.dir == nil {
		d, err := f.fsys.directory(f.fi)
		if err != nil {
			return nil, f.pathError("readdir", err)
		}
		f.dir = d
	}
	rest := f.dir.entries[f.dirPos:]
	if n > 0 && len(rest) == 0 {
		return nil, io.EOF
	}
	if n > 0 && n < len(rest) {
		rest = rest[:n]
	}
	ents, err := f.fsys.dirEntries(rest, f.fi.icb)
	f.dirPos += len(ents)
	if err != nil {
		return ents, f.pathError("readdir", err)
	}
	return ents, nil
}

// Close closes the file. Closing it again fails with an error matching
// fs.ErrClosed.
func (f *File) Close() error {
	if f.closed.Swap(true) {
		return f.pathError("close", fs.ErrClosed)
	}
	return nil
}

// Extent is a recorded piece of a file's data: Length bytes from byte Offset
// of the file, stored from byte Position of the image.
type Extent struct {
	Offset, Length, Position int64
}

// Extents returns where the data of the file is recorded in the image, in
// file order, so that a caller can read it along with the rest of the image.
// Bytes of the file that no extent covers read as zeros. ok is false when the
// data cannot be located this way: for a directory, for data embedded in the
// file entry, and for a real-time file without [ReadRealTimeFiles].
func (f *File) Extents() (extents []Extent, ok bool) {
	e := f.e
	if f.check("read", true) != nil || e.raw.ICB.Form() == desc.FormEmbedded ||
		e.fileType == fileTypeRealTime && !f.fsys.readRealTime {
		return nil, false
	}
	for _, x := range e.ext {
		if length := min(x.length, e.size-x.off); x.pos >= 0 && length > 0 {
			extents = append(extents, Extent{Offset: x.off, Length: length, Position: x.pos})
		}
	}
	return extents, true
}
