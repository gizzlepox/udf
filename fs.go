package udf

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/gizzlepox/udf/internal/cs0"
	"github.com/gizzlepox/udf/internal/desc"
	"github.com/gizzlepox/udf/internal/udferr"
)

// FS is the default file set (UDF 2.50 2.3.2) of a UDF volume as an
// io/fs file system. It implements fs.FS, fs.ReadDirFS, fs.StatFS,
// fs.ReadFileFS and fs.ReadLinkFS. Names are io/fs paths: unrooted, slash
// separated, case-sensitive (UDF 2.50 4.2.2.1.5 step 1).
//
// Open, Stat, ReadDir and ReadFile follow symbolic links in every element
// of the path; Lstat and ReadLink follow them in every element but the
// last. A link is resolved inside the volume: a relative target from the
// directory holding the link, an absolute one from the root, at most 40
// links per lookup, and never above the root (fs.ErrNotExist).
//
// Errors of the path methods are *fs.PathError values around
// fs.ErrInvalid (a path that is not fs.ValidPath, or an operation on the
// wrong kind of file), fs.ErrNotExist, or the errors of the package.
//
// The methods of an FS are safe for concurrent use when the io.ReaderAt it
// was opened on is. An FS caches what it reads of the volume structure
// (bounded, design 10.3), so the image must not change while it is used.
type FS struct {
	rd   *reader
	vol  *volume
	sp   *space
	root *entry
	info VolumeInfo
	icb  desc.LBAddr // Root Directory ICB of the File Set Descriptor (ECMA-167 4/14.1.15)

	// Caches (design 10.3), keyed by the ICB a FID names: parsed
	// directories and entries, immutable once added. parents is the
	// directory parent map of checkDir (design 6.5).
	dirs         *lru[icbKey, *directory]
	entries      *lru[icbKey, *entry]
	parents      *lru[icbKey, desc.LBAddr]
	readRealTime bool
}

// icbKey is the cache key of an ICB address: the partition reference
// number above the logical block number, an integer so that a cache hit
// costs one fast map access.
type icbKey uint64

// keyOf returns the cache key of at.
func keyOf(at desc.LBAddr) icbKey { return icbKey(at.Partition)<<32 | icbKey(at.Block) }

// Option configures Open. Options are applied before reading the volume.
type Option func(*openOptions)

type openOptions struct{ readRealTime bool }

// ReadRealTimeFiles permits reading file type 249 data from a raw image.
// By default, reading these UDF real-time files is unsupported because the
// standard requires special drive commands to access them.
func ReadRealTimeFiles() Option { return func(o *openOptions) { o.readRealTime = true } }

// Open reads the volume structure of the image r of size bytes and the
// File Set Descriptor of its default file set (design 10.2): the Volume
// Recognition Sequence, an anchor, a Volume Descriptor Sequence, the
// Logical Volume Integrity Sequence, the partitions, the File Set
// Descriptor Sequence and the root directory entry. Nothing else is read
// until asked.
//
// An image that is no UDF volume gives an error matching ErrNotUDF; a
// volume that breaks a rule of the standards a *CorruptError; a feature the
// package does not implement an *UnsupportedError. An image that ends
// inside a partition opens as long as these structures lie inside it;
// reads of data past its end then fail with a *CorruptError wrapping
// io.ErrUnexpectedEOF. Options configure behavior such as real-time file
// data access.
func Open(r io.ReaderAt, size int64, options ...Option) (*FS, error) {
	var opts openOptions
	for _, option := range options {
		if option != nil {
			option(&opts)
		}
	}
	rd, err := newReader(r, size)
	if err != nil {
		return nil, err
	}
	vol, err := readVolume(rd)
	if err != nil {
		return nil, err
	}
	sp, err := newSpace(vol)
	if err != nil {
		return nil, err
	}
	fsd, err := sp.readFileSet()
	if err != nil {
		return nil, err
	}
	root, err := sp.readEntry(fsd.Root)
	if err != nil {
		return nil, err
	}
	if root.fileType != fileTypeDirectory {
		return nil, &udferr.CorruptError{
			Structure: "File Set Descriptor", Section: "ECMA-167 4/14.1.15", Offset: sp.blockOffset(root.addr),
			Reason: "the Root Directory ICB names an entry of file type " + strconv.Itoa(int(root.fileType)),
		}
	}
	return &FS{
		rd: rd, vol: vol, sp: sp, root: root, info: volumeInfo(vol), icb: fsd.Root.Location, readRealTime: opts.readRealTime,
		dirs:    newWeightedLRU[icbKey, *directory](dirCacheEntries, dirCacheBytes, directoryWeight),
		entries: newWeightedLRU[icbKey, *entry](entryCacheEntries, entryCacheBytes, entryWeight),
		parents: newLRU[icbKey, desc.LBAddr](dirParentEntries),
	}, nil
}

// Revision returns the UDF revision of the Logical Volume Descriptor's
// Domain Identifier, BCD, for example 0x0250 (UDF 2.50 2.1.5.3).
func (f *FS) Revision() uint16 { return f.info.Revision }

// VolumeID returns the Volume Identifier of the Primary Volume Descriptor
// (ECMA-167 3/10.1.4), or "" when it is invalid.
func (f *FS) VolumeID() string { return f.info.VolumeID }

// VolumeInfo describes the volume.
func (f *FS) VolumeInfo() VolumeInfo { return f.info }

// Open opens the named file, following symbolic links. A directory opens
// as an fs.ReadDirFile. The result is a *File.
func (f *FS) Open(name string) (fs.File, error) {
	file, err := f.OpenFile(name)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// OpenFile is Open with the concrete result type.
func (f *FS) OpenFile(name string) (*File, error) {
	fi, err := f.resolve("open", name, true)
	if err != nil {
		return nil, err
	}
	return &File{fsys: f, name: name, fi: fi, e: fi.e}, nil
}

// Stat describes the named file, following symbolic links. The name of the
// result is the last element of name.
func (f *FS) Stat(name string) (fs.FileInfo, error) {
	fi, err := f.resolve("stat", name, true)
	if err != nil {
		return nil, err
	}
	return fi, nil
}

// Lstat describes the named file without following a symbolic link in the
// last element.
func (f *FS) Lstat(name string) (fs.FileInfo, error) {
	fi, err := f.resolve("lstat", name, false)
	if err != nil {
		return nil, err
	}
	return fi, nil
}

// ReadDir lists the named directory sorted by name (the fs.ReadDirFS
// contract), following symbolic links in name. Its entries describe the
// files themselves: a symbolic link is listed as a link (fs.ModeSymlink).
// When an entry cannot be read, the entries read before it are returned
// with the error.
func (f *FS) ReadDir(name string) ([]fs.DirEntry, error) {
	fi, err := f.resolve("readdir", name, true)
	if err != nil {
		return nil, err
	}
	d, err := f.directory(fi)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	ents, err := f.dirEntries(d.entries, fi.icb)
	slices.SortFunc(ents, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	if err != nil {
		return ents, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	return ents, nil
}

// ReadFile reads the whole named file, following symbolic links. It
// allocates the Information Length the entry records (ECMA-167 4/14.9.10),
// whatever it is (design 7, decision 10): for a large stream, or an image
// that is not trusted, File.ReadAt reads parts of it instead.
func (f *FS) ReadFile(name string) ([]byte, error) {
	fi, err := f.resolve("readfile", name, true)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: errIsDir}
	}
	if fi.e.size > math.MaxInt {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: errTooLarge}
	}
	b := make([]byte, fi.e.size)
	if n, err := fi.e.readAtWithOption(f.rd.data, b, 0, f.readRealTime); err != nil && (n < len(b) || !errors.Is(err, io.EOF)) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: err}
	}
	return b, nil
}

// ReadLink returns the target of the named symbolic link (file type 12,
// ECMA-167 4/14.6.6), built from the Path Components of its pathname
// (4/8.7, 4/14.16; UDF 2.50 2.3.12) as described by linkTarget.
func (f *FS) ReadLink(name string) (string, error) {
	fi, err := f.resolve("readlink", name, false)
	if err != nil {
		return "", err
	}
	if fi.e.fileType != fileTypeSymlink {
		return "", &fs.PathError{Op: "readlink", Path: name, Err: errNotLink}
	}
	t, err := f.linkTarget(fi.e)
	if err != nil {
		return "", &fs.PathError{Op: "readlink", Path: name, Err: err}
	}
	return t.String(), nil
}

// kindError is the error of an operation on the wrong kind of file; it
// matches fs.ErrInvalid.
type kindError string

func (e kindError) Error() string        { return string(e) }
func (e kindError) Is(target error) bool { return target == fs.ErrInvalid }

const (
	errIsDir    = kindError("is a directory")
	errNotDir   = kindError("not a directory")
	errNotLink  = kindError("not a symbolic link")
	errTooLarge = kindError("file too large for memory")
)

// resolve walks name from the root directory and describes the file it
// names; with follow, a symbolic link in the last element is followed
// too. Errors are *fs.PathError values with op and name: fs.ErrInvalid
// when name is not fs.ValidPath, fs.ErrNotExist when an element is
// missing, is not a directory where one is needed, or a link leads above
// the root, and the errors of the package otherwise.
func (f *FS) resolve(op, name string, follow bool) (fileInfo, error) {
	if !fs.ValidPath(name) {
		return fileInfo{}, &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	fi, err := f.walk(name, follow)
	if err != nil {
		return fileInfo{}, &fs.PathError{Op: op, Path: name, Err: err}
	}
	return fi, nil
}

// walk resolves the valid path name iteratively (design 9: no recursion).
// Every directory it looks a name up in is checked by checkDir, and a
// directory that is already on the path is a cycle, a *CorruptError
// (ECMA-167 4/8.6: a directory has one parent), so that a hierarchy whose
// parent FIDs are missing still cannot lead a walk in circles.
// The directories from the root to the current one are kept on a stack,
// so the component ".." of a link (Component Type 3, ECMA-167 4/14.16.1.1)
// returns to the directory the walk came from; a link's components replace
// the link in the elements still to resolve, relative to the directory
// holding the link (4/8.7), or to the root for an absolute target. At most
// 4096 elements and 40 links are resolved per lookup (design 9); more is a
// *CorruptError with Reason "limit".
func (f *FS) walk(name string, follow bool) (fileInfo, error) {
	type frame struct {
		e      *entry
		d      *directory  // the parsed directory e when the directory cache held it, else nil
		icb    desc.LBAddr // ICB the entry was reached by (ECMA-167 4/14.4.5)
		hidden bool
	}
	// The elements still to resolve are those of links (todo, the next one
	// last), then those of name not yet taken (rest).
	var todo []string
	rest := name
	if name == "." {
		rest = ""
	}
	pending := func() bool { return len(todo) > 0 || rest != "" }
	var buf [16]frame // the stack of a path of up to 15 elements without links needs no allocation
	stack := buf[:1]
	if n := strings.Count(rest, "/") + 2; n > len(buf) {
		stack = make([]frame, 1, n) // grows only through links
	}
	stack[0] = frame{e: f.root, icb: f.icb}
	parentOf := func(i int) desc.LBAddr { return stack[max(i-1, 0)].icb } // the root is its own parent (4/8.6)
	elems, hops := 0, 0
	for pending() {
		var c string
		if n := len(todo); n > 0 {
			c, todo = todo[n-1], todo[:n-1]
		} else if i := strings.IndexByte(rest, '/'); i >= 0 {
			c, rest = rest[:i], rest[i+1:]
		} else {
			c, rest = rest, ""
		}
		elems++
		if elems > maxPathComponents {
			return fileInfo{}, &udferr.CorruptError{Structure: "pathname", Section: "ECMA-167 4/8.7", Offset: -1, Reason: "limit"}
		}
		top := len(stack) - 1
		if c == "." {
			continue
		}
		if stack[top].e.fileType != fileTypeDirectory {
			return fileInfo{}, fs.ErrNotExist // a file in the middle of the path, also before ".."
		}
		if c == ".." {
			if top == 0 {
				return fileInfo{}, fs.ErrNotExist // a link leads above the root
			}
			stack = stack[:top]
			continue
		}
		d := stack[top].d
		if d == nil {
			var err error
			if d, err = f.loadDir(stack[top].e, stack[top].icb); err != nil {
				return fileInfo{}, err
			}
		}
		if err := f.checkDir(d, stack[top].e, stack[top].icb, parentOf(top)); err != nil {
			return fileInfo{}, err
		}
		de, ok := d.lookup(c)
		if !ok {
			return fileInfo{}, fs.ErrNotExist
		}
		e, cd, err := f.child(de)
		if err != nil {
			return fileInfo{}, err
		}
		if e.fileType == fileTypeSymlink && (pending() || follow) {
			hops++
			if hops > maxSymlinkHops {
				return fileInfo{}, &udferr.CorruptError{
					Structure: "symbolic link", Section: "ECMA-167 4/8.7", Offset: f.sp.blockOffset(e.addr), Reason: "limit",
				}
			}
			t, err := f.linkTarget(e)
			if err != nil {
				return fileInfo{}, err
			}
			if t.abs {
				stack = stack[:1]
			}
			for _, x := range slices.Backward(t.elems) {
				todo = append(todo, x)
			}
			continue
		}
		if e.fileType == fileTypeDirectory {
			for _, fr := range stack {
				if fr.icb == de.icb.Location {
					return fileInfo{}, &udferr.CorruptError{
						Structure: "directory", Section: "ECMA-167 4/8.6", Offset: f.sp.blockOffset(e.addr),
						Reason: strconv.Quote(c) + " names a directory on its own path (a directory has one parent)",
					}
				}
			}
		}
		stack = append(stack, frame{e, cd, de.icb.Location, de.hidden})
	}
	top := len(stack) - 1
	return fileInfo{
		name: path.Base(name), e: stack[top].e, hidden: stack[top].hidden,
		icb: stack[top].icb, parent: parentOf(top),
	}, nil
}

// child reads the entry a directory entry names (ECMA-167 4/14.4.5),
// through the entry cache. Its File Type must be one a directory may
// reference (readEntry; UDF 2.50 2.3.5.2), and it is a directory (type 4)
// exactly when the FID has the Directory bit (4/14.4.3); a mismatch is a
// *CorruptError. Errors are not cached. For a FID with the Directory bit
// whose directory the directory cache holds, the entry comes from there,
// and the parsed directory is returned too, else d is nil.
func (f *FS) child(de dirent) (e *entry, d *directory, err error) {
	k := keyOf(de.icb.Location)
	if de.isDir {
		if cd, ok := f.dirs.get(k); ok {
			return cd.entry, cd, nil // a directory: file type 4, as the Directory bit says
		}
	}
	e, ok := f.entries.get(k)
	if !ok {
		if e, err = f.sp.readEntry(de.icb); err != nil {
			return nil, nil, err
		}
		f.entries.add(k, e)
	}
	if isDir := e.fileType == fileTypeDirectory; isDir != de.isDir {
		return nil, nil, &udferr.CorruptError{
			Structure: "File Identifier Descriptor", Section: "ECMA-167 4/14.4.3", Offset: f.sp.blockOffset(e.addr),
			Reason: "the Directory bit of " + strconv.Quote(de.name) + " is " + strconv.FormatBool(de.isDir) +
				", the entry has file type " + strconv.Itoa(int(e.fileType)),
		}
	}
	return e, nil, nil
}

// directory parses the directory fi describes, checked by readDir, or
// fails with errNotDir when it is no directory.
func (f *FS) directory(fi fileInfo) (*directory, error) {
	if fi.e.fileType != fileTypeDirectory {
		return nil, errNotDir
	}
	return f.readDir(fi.e, fi.icb, fi.parent)
}

// readDir parses the directory e, reached by the ICB icb from the
// directory with ICB parent (the root from itself), through the directory
// cache (loadDir), and checks it (checkDir).
func (f *FS) readDir(e *entry, icb, parent desc.LBAddr) (*directory, error) {
	d, err := f.loadDir(e, icb)
	if err != nil {
		return nil, err
	}
	if err := f.checkDir(d, e, icb, parent); err != nil {
		return nil, err
	}
	return d, nil
}

// loadDir parses the directory e, the entry of the ICB icb, or returns it
// from the directory cache. The parsed directory records e and the first
// entry with the Directory bit naming icb itself, for checkDir. Errors are
// not cached.
func (f *FS) loadDir(e *entry, icb desc.LBAddr) (*directory, error) {
	k := keyOf(icb)
	if d, ok := f.dirs.get(k); ok {
		return d, nil
	}
	d, err := f.sp.readDirectory(e)
	if err != nil {
		return nil, err
	}
	d.entry, d.selfLink = e, -1
	for i, c := range d.entries {
		if c.isDir && c.icb.Location == icb {
			d.selfLink = i
			break
		}
	}
	f.dirs.add(k, d)
	return d, nil
}

// checkDir checks the hierarchy at the directory d, the entry e reached
// by the ICB icb from the directory with ICB parent (the root from
// itself), on every lookup in it and every listing of it, cached or not
// (design 6.5): a directory has one parent and the parent of the root is
// the root (ECMA-167 4/8.6), so a parent FID (4/14.4.3) must name parent.
// A FID with the Directory bit naming the directory itself is a hard link
// to it (UDF 2.50 2.3.6.8). Either is a *CorruptError.
//
// A directory with no parent FID, or whose parent FID names the directory
// itself (winiso records that in every directory, design 3.3 quirk 8),
// says nothing about its parent; for it the directory parent map of the
// FS keeps the first parent it was reached from, and reaching it from
// another parent is a hard link to a directory (UDF 2.50 2.3.6.8,
// ECMA-167 4/8.6), a *CorruptError. On a valid volume every directory has
// one parent, so the map never reports an error there, in any order of
// access. The map holds at most 65536 directories (design 9) and forgets
// the least recently checked: a directory reached again after it was
// forgotten is recorded anew, never reported, and the check of a
// directory on its own path (walk) remains. With the check of two FIDs
// naming one directory (readDirectory), a corrupt hierarchy cannot make a
// walk revisit a directory.
func (f *FS) checkDir(d *directory, e *entry, icb, parent desc.LBAddr) error {
	if d.hasParent && d.parent != parent && d.parent != icb {
		return &udferr.CorruptError{
			Structure: "File Identifier Descriptor", Section: "ECMA-167 4/8.6", Offset: f.sp.blockOffset(e.addr),
			Reason: "the parent FID names the ICB at " + blockName(d.parent) +
				", the directory was reached from the one at " + blockName(parent),
		}
	}
	if d.selfLink >= 0 {
		return &udferr.CorruptError{
			Structure: "File Identifier Descriptor", Section: "UDF 2.50 2.3.6.8", Offset: f.sp.blockOffset(e.addr),
			Reason: "the directory lists itself as " + strconv.Quote(d.entries[d.selfLink].name) +
				": a hard link to a directory",
		}
	}
	if !d.hasParent || d.parent == icb {
		if first, _ := f.parents.getOrAdd(keyOf(icb), parent); first != parent {
			return &udferr.CorruptError{
				Structure: "directory", Section: "UDF 2.50 2.3.6.8", Offset: f.sp.blockOffset(e.addr),
				Reason: "reached from the directory at " + blockName(parent) + " and from the one at " +
					blockName(first) + ": a hard link to a directory (ECMA-167 4/8.6: a directory has one parent)",
			}
		}
	}
	return nil
}

// blockName names logical block at for an error.
func blockName(at desc.LBAddr) string {
	return "block " + strconv.FormatUint(uint64(at.Block), 10) + " of partition " + strconv.Itoa(int(at.Partition))
}

// dirEntries reads the entries des of the directory with ICB dir name and
// returns them as directory entries in the same order; on an error, those
// read before it with the error.
func (f *FS) dirEntries(des []dirent, dir desc.LBAddr) ([]fs.DirEntry, error) {
	out := make([]fs.DirEntry, 0, len(des))
	for _, de := range des {
		e, _, err := f.child(de)
		if err != nil {
			return out, err
		}
		out = append(out, dirEntry{fileInfo{name: de.name, e: e, hidden: de.hidden, icb: de.icb.Location, parent: dir}})
	}
	return out, nil
}

// pathname is the target of a symbolic link: absolute (from the root) or
// relative (from the directory holding the link), and its elements, each a
// name, "." or "..".
type pathname struct {
	abs   bool
	elems []string
}

// String returns the target as a slash separated path, with a leading
// slash when it is absolute.
func (p pathname) String() string {
	s := strings.Join(p.elems, "/")
	if p.abs {
		return "/" + s
	}
	return s
}

// maxPathname bounds the data of a symbolic link read into memory: a
// pathname of more Path Components (4 bytes and at most 255 identifier
// bytes each, ECMA-167 4/14.16.1) than a lookup resolves (design 9) cannot
// be followed.
const maxPathname = maxPathComponents * (4 + 255)

// linkTarget reads the pathname recorded as the data of the symbolic link
// e (ECMA-167 4/8.7, 4/14.16; UDF 2.50 2.3.12). Its length must be greater
// than 0 (4/8.7). Component Type 1 with L_CI 0 (the root of the file
// system) and 2 (the root of the directory hierarchy) start an absolute
// path, dropping the components before them, which they make irrelevant;
// type 1 with L_CI > 0 names a root subject to agreement and is an
// *UnsupportedError (4/14.16.1.1). Type 3 is "..", type 4 ".", type 5 the
// Component Identifier, OSTA CS0 (UDF 2.50 2.1.1), as the directory lists
// it: decoded and, when it is not a valid io/fs name, translated (UDF 2.50
// 4.2.2.1.5), so that it names the same entry as the listing. The
// Component File Version Number is ignored (UDF 2.50 2.3.12.1.1).
func (f *FS) linkTarget(e *entry) (pathname, error) {
	off := f.sp.blockOffset(e.addr)
	if e.size == 0 {
		return pathname{}, &udferr.CorruptError{
			Structure: "pathname", Section: "ECMA-167 4/8.7", Offset: off, Reason: "a pathname of length 0",
		}
	}
	if e.size > maxPathname {
		return pathname{}, &udferr.CorruptError{Structure: "pathname", Section: "ECMA-167 4/8.7", Offset: off, Reason: "limit"}
	}
	b := make([]byte, e.size)
	if _, err := e.readAtWithOption(f.rd.data, b, 0, f.readRealTime); err != nil {
		return pathname{}, err
	}
	pcs, err := desc.ParsePathname(b)
	if err != nil {
		return pathname{}, udferr.WithOffset(err, off)
	}
	var p pathname
	for _, c := range pcs {
		switch c.Type {
		case 1:
			if len(c.Identifier) > 0 {
				return pathname{}, &UnsupportedError{Feature: "pathname root subject to agreement", Section: "ECMA-167 4/14.16.1.1"}
			}
			p = pathname{abs: true}
		case 2:
			p = pathname{abs: true}
		case 3:
			p.elems = append(p.elems, "..")
		case 4:
			p.elems = append(p.elems, ".")
		default: // 5; ParsePathname rejects the reserved types
			bad := func(reason string) error {
				return &udferr.CorruptError{Structure: "Path Component", Section: "UDF 2.50 2.1.1", Offset: off, Reason: reason}
			}
			_, id, err := cs0.Units(c.Identifier)
			if err != nil {
				return pathname{}, bad("component identifier: " + err.Error())
			}
			if id == 254 || id == 255 {
				return pathname{}, bad("compression ID " + strconv.Itoa(int(id)) + " outside a deleted FID")
			}
			name, _, err := cs0.FileName(c.Identifier)
			if err != nil {
				return pathname{}, bad("component identifier: " + err.Error())
			}
			p.elems = append(p.elems, name)
		}
	}
	return p, nil
}
