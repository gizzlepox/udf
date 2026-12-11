package skelgen

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gizzlepox/udf/internal/skel"
)

// Entry is one listed item: a directory, or a file with its size, the
// SHA-256 of its content and the SHA-256 of its sampled windows
// (skel.Windows, concatenated in order).
type Entry struct {
	Path          string
	Dir           bool
	Size          int64
	SHA256        string
	WindowsSHA256 string
}

// Status is how 7-Zip ended on the image the listing was taken from.
type Status string

// Statuses.
const (
	StatusOK           Status = "ok"
	StatusHeadersError Status = "headers-error"
)

// Listing is an expected listing file (testdata/expected/<fixture>.txt).
type Listing struct {
	Fixture         string
	ImageSize       int64
	SevenZipVersion string
	Normalized      bool // FID CRC lengths were normalised before 7-Zip read the image
	SevenZipStatus  Status
	Entries         []Entry
}

// Write writes the listing in the expected file format, entries sorted by
// path.
func (l Listing) Write(w io.Writer) error {
	bw := bufio.NewWriter(w)
	norm := "no"
	if l.Normalized {
		norm = "fid-crc-length"
	}
	fmt.Fprintf(bw, "# fixture: %s\n# image-size: %d\n# 7z: %s\n# normalized: %s\n# 7z-status: %s\n",
		l.Fixture, l.ImageSize, l.SevenZipVersion, norm, l.SevenZipStatus)
	es := slices.Clone(l.Entries)
	slices.SortFunc(es, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	for _, e := range es {
		if e.Dir {
			fmt.Fprintf(bw, "D\t%s\n", e.Path)
		} else {
			fmt.Fprintf(bw, "F\t%s\t%d\t%s\t%s\n", e.Path, e.Size, e.SHA256, e.WindowsSHA256)
		}
	}
	return bw.Flush()
}

// ParseListing reads a listing written by Write.
func ParseListing(r io.Reader) (Listing, error) {
	var l Listing
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		bad := func() (Listing, error) { return Listing{}, fmt.Errorf("listing line %d: %q", n, line) }
		if v, ok := strings.CutPrefix(line, "# "); ok {
			k, val, ok := strings.Cut(v, ": ")
			if !ok {
				return bad()
			}
			switch k {
			case "fixture":
				l.Fixture = val
			case "image-size":
				size, err := strconv.ParseInt(val, 10, 64)
				if err != nil {
					return bad()
				}
				l.ImageSize = size
			case "7z":
				l.SevenZipVersion = val
			case "7z-status":
				switch st := Status(val); st {
				case StatusOK, StatusHeadersError:
					l.SevenZipStatus = st
				default:
					return bad()
				}
			case "normalized":
				switch val {
				case "no":
				case "fid-crc-length":
					l.Normalized = true
				default:
					return bad()
				}
			default:
				return bad()
			}
			continue
		}
		f := strings.Split(line, "\t")
		switch {
		case len(f) == 2 && f[0] == "D":
			l.Entries = append(l.Entries, Entry{Path: f[1], Dir: true})
		case len(f) == 5 && f[0] == "F":
			size, err := strconv.ParseInt(f[2], 10, 64)
			if err != nil || size < 0 {
				return bad()
			}
			l.Entries = append(l.Entries, Entry{Path: f[1], Size: size, SHA256: f[3], WindowsSHA256: f[4]})
		default:
			return bad()
		}
	}
	return l, sc.Err()
}

// parseSLT reads the output of `7z l -slt`: the version line (the first
// line) and the Path, Folder and Size lines of the blocks after the
// "----------" separator.
func parseSLT(out []byte) (version string, entries []Entry) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	started := false
	for sc.Scan() {
		line := sc.Text()
		if version == "" && strings.HasPrefix(line, "7-Zip") {
			version = line
		}
		if line == "----------" {
			started = true
			continue
		}
		if !started {
			continue
		}
		k, v, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		switch k {
		case "Path":
			entries = append(entries, Entry{Path: v})
		case "Folder":
			if n := len(entries); n > 0 {
				entries[n-1].Dir = v == "+"
			}
		case "Size":
			if n := len(entries); n > 0 && v != "" {
				entries[n-1].Size, _ = strconv.ParseInt(v, 10, 64)
			}
		}
	}
	return version, entries
}

// SevenZipError is a run of 7-Zip that failed: a non-zero exit status, or
// no entries listed. The only failure ever accepted is exit status 2 with
// exactly the Headers Error messages, and only when listing and extracting
// the normalised copy of an image that 7-Zip refused (see Oracle).
type SevenZipError struct {
	Args   []string
	Err    error
	Output string
}

func (e *SevenZipError) Error() string {
	return fmt.Sprintf("7z %s: %v\n%s", strings.Join(e.Args, " "), e.Err, e.Output)
}

// headersErrorOnly reports whether a failed 7-Zip run reported nothing but
// exit status 2, "Headers Error" and "There are data after the end of
// archive": 7-Zip looks for the end anchor after the last extent it read and
// does not expect the structures recorded after the reserve VDS there. Lines
// of the form "key = value" (the listing) are not examined.
func headersErrorOnly(err error, out string) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(out, "Headers Error") {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.Contains(line, " = "),
			line == "ERRORS:", line == "WARNINGS:", line == "Headers Error",
			line == "There are data after the end of archive",
			line == "Errors: 1", line == "Warnings: 1":
		case strings.Contains(strings.ToLower(line), "error"),
			strings.Contains(strings.ToLower(line), "unsupported"),
			strings.Contains(strings.ToLower(line), "warning"):
			return false
		}
	}
	return true
}

// run7z runs 7-Zip. Any failure is an error, except that with allowHeaders
// a Headers Error alone (headersErrorOnly) is returned as
// StatusHeadersError.
func run7z(ctx context.Context, sevenZip string, allowHeaders bool, args ...string) ([]byte, Status, error) {
	cmd := exec.CommandContext(ctx, sevenZip, args...) //nolint:gosec // G204: the caller names the 7-Zip executable
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	all := o.String() + e.String()
	switch {
	case err == nil:
		return o.Bytes(), StatusOK, nil
	case allowHeaders && headersErrorOnly(err, all):
		return o.Bytes(), StatusHeadersError, nil
	}
	return nil, "", &SevenZipError{Args: args, Err: err, Output: all}
}

// SevenZipList runs `7z l -slt -tudf` on path and returns the listed paths,
// directory flags and sizes in 7-Zip's order. Any 7-Zip error fails.
func SevenZipList(ctx context.Context, sevenZip, path string) ([]Entry, error) {
	_, es, _, err := sevenZipList(ctx, sevenZip, path, false)
	return es, err
}

func sevenZipList(ctx context.Context, sevenZip, path string, allowHeaders bool) (string, []Entry, Status, error) {
	args := []string{"l", "-slt", "-tudf", path}
	out, st, err := run7z(ctx, sevenZip, allowHeaders, args...)
	if err != nil {
		return "", nil, "", err
	}
	v, es := parseSLT(out)
	if len(es) == 0 {
		return "", nil, "", &SevenZipError{Args: args, Err: errors.New("empty listing"), Output: string(out)}
	}
	return v, es, st, nil
}

// normalized returns a copy of im in which the FID chains of the stored
// sectors have their CRC lengths normalised (NormalizeFIDCRCLength) and the
// number of FIDs changed.
func normalized(im *skel.Image) (*skel.Image, int) {
	cp := *im
	cp.Stored = make(map[uint64][]byte, len(im.Stored))
	keys := make([]uint64, 0, len(im.Stored))
	for s, b := range im.Stored {
		cp.Stored[s] = bytes.Clone(b)
		keys = append(keys, s)
	}
	slices.Sort(keys)
	total := 0
	var skipUntil uint64
	for i, s := range keys {
		b := cp.Stored[s]
		if s < skipUntil || s <= lowSectors || !validTag(b) || binary.LittleEndian.Uint16(b) != tagFID {
			continue
		}
		j := i + 1
		for j < len(keys) && keys[j] == keys[j-1]+1 {
			j++
		}
		buf := make([]byte, 0, (j-i)*skel.SectorSize)
		for _, k := range keys[i:j] {
			buf = append(buf, cp.Stored[k]...)
		}
		end, changed := NormalizeFIDCRCLength(buf)
		total += changed
		for n, k := range keys[i:j] {
			copy(cp.Stored[k], buf[n*skel.SectorSize:])
		}
		skipUntil = s + uint64((end+skel.SectorSize-1)/skel.SectorSize)
		if end%skel.SectorSize == 0 {
			skipUntil = s + uint64(end/skel.SectorSize)
		}
	}
	return &cp, total
}

func materialize(im *skel.Image, path string) error {
	f, err := os.Create(path) //nolint:gosec // G304: path lies in the caller's temporary directory
	if err != nil {
		return err
	}
	if err := im.Materialize(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Oracle materialises im as a sparse file in tmpDir, lists it with 7-Zip and
// streams every file through `7z x -so` to hash it. Any 7-Zip error on the
// image fails, except a refusal of an image whose FID CRC lengths can be
// normalised: then the listing and hashes come from the normalised copy,
// Normalized is set, and on that copy alone exit status 2 with only a
// Headers Error is accepted and recorded in SevenZipStatus. Oracle sets
// ImageSize; Fixture is left to the caller.
func Oracle(ctx context.Context, im *skel.Image, sevenZip, tmpDir string) (Listing, error) {
	return oracle(ctx, im, sevenZip, tmpDir, true)
}

// Probe lists im with 7-Zip as Oracle does, normalising and accepting a
// Headers Error by the same rules, but leaves the hashes empty: the copy it
// materialises holds the stored sectors only, so probing costs a few
// megabytes whatever the image size. It tells whether Oracle can list the
// skeleton before Oracle writes the stamps.
func Probe(ctx context.Context, im *skel.Image, sevenZip, tmpDir string) (Listing, error) {
	bare := &skel.Image{Size: im.Size, Stored: im.Stored}
	return oracle(ctx, bare, sevenZip, tmpDir, false)
}

func oracle(ctx context.Context, im *skel.Image, sevenZip, tmpDir string, hash bool) (Listing, error) {
	dir, err := os.MkdirTemp(tmpDir, "udfskel")
	if err != nil {
		return Listing{}, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "image.udf")
	if err := materialize(im, path); err != nil {
		return Listing{}, err
	}
	l := Listing{ImageSize: im.Size}
	version, entries, status, err := sevenZipList(ctx, sevenZip, path, false)
	if err != nil {
		var se *SevenZipError
		if !errors.As(err, &se) {
			return Listing{}, err
		}
		norm, changed := normalized(im)
		if changed == 0 {
			return Listing{}, err
		}
		if err := os.Remove(path); err != nil {
			return Listing{}, err
		}
		path = filepath.Join(dir, "image-normalized.udf")
		if err := materialize(norm, path); err != nil {
			return Listing{}, err
		}
		if version, entries, status, err = sevenZipList(ctx, sevenZip, path, true); err != nil {
			return Listing{}, fmt.Errorf("after normalising %d FIDs: %w", changed, err)
		}
		l.Normalized = true
	}
	l.SevenZipVersion = version
	if hash {
		xstatus, err := hashEntries(ctx, sevenZip, path, entries, l.Normalized)
		if err != nil {
			return Listing{}, err
		}
		if xstatus != StatusOK {
			status = xstatus
		}
	}
	l.SevenZipStatus = status
	l.Entries = entries
	return l, nil
}

// hashEntries streams `7z x -so`, which writes the files in listing order,
// and fills SHA256 and WindowsSHA256 of the file entries. The stream must
// hold exactly the listed bytes.
func hashEntries(ctx context.Context, sevenZip, path string, entries []Entry, allowHeaders bool) (Status, error) {
	args := []string{"x", "-so", "-tudf", "-bd", path}
	cmd := exec.CommandContext(ctx, sevenZip, args...) //nolint:gosec // G204: the caller names the 7-Zip executable
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		return "", err
	}
	br := bufio.NewReaderSize(stdout, 1<<20)
	var herr error
	for i := range entries {
		e := &entries[i]
		if e.Dir {
			continue
		}
		if herr = hashFile(br, e); herr != nil {
			herr = fmt.Errorf("%s: %w", e.Path, herr)
			break
		}
	}
	if herr == nil {
		if n, _ := io.Copy(io.Discard, br); n != 0 {
			herr = fmt.Errorf("7z x streamed %d bytes beyond the listed files", n)
		}
	} else {
		_, _ = io.Copy(io.Discard, br)
	}
	status := StatusOK
	if werr := cmd.Wait(); werr != nil {
		if !allowHeaders || !headersErrorOnly(werr, errOut.String()) {
			return "", &SevenZipError{Args: args, Err: werr, Output: errOut.String()}
		}
		status = StatusHeadersError
	}
	return status, herr
}

func hashFile(r io.Reader, e *Entry) error {
	full, win := sha256.New(), sha256.New()
	var pos int64
	for _, w := range skel.Windows(e.Size) {
		if _, err := io.CopyN(full, r, w.Off-pos); err != nil {
			return err
		}
		if _, err := io.CopyN(io.MultiWriter(full, win), r, w.Len); err != nil {
			return err
		}
		pos = w.Off + w.Len
	}
	if _, err := io.CopyN(full, r, e.Size-pos); err != nil {
		return err
	}
	e.SHA256 = hex.EncodeToString(full.Sum(nil))
	e.WindowsSHA256 = hex.EncodeToString(win.Sum(nil))
	return nil
}
