// Package udferr holds the error types of the udf package. The udf package
// re-exports them, so callers never import this package.
package udferr

import (
	"errors"
	"fmt"
	"strconv"
)

// ErrNotUDF reports that the image is not a UDF volume: no NSR02 or NSR03
// extended area, no valid anchor, or a domain other than *OSTA UDF Compliant.
var ErrNotUDF = errors.New("udf: not a UDF volume")

// ErrCorrupt is matched by every error caused by a volume that breaks a
// rule of ECMA-167 or the UDF specification.
var ErrCorrupt = errors.New("udf: corrupt volume")

// CorruptError describes the structure that failed verification and the
// clause that was violated. It matches ErrCorrupt and, when set, Err.
type CorruptError struct {
	Structure string // e.g. "File Entry"
	Section   string // clause enforced, e.g. "ECMA-167 4/14.9"
	Offset    int64  // byte offset in the image; -1 when unknown
	Reason    string
	Err       error // optional cause
}

// Error implements error.
func (e *CorruptError) Error() string {
	s := "udf: corrupt " + e.Structure
	if e.Offset >= 0 {
		s += " at byte " + strconv.FormatInt(e.Offset, 10)
	}
	s += " (" + e.Section + "): " + e.Reason
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

// Unwrap returns ErrCorrupt, followed by Err when it is set.
func (e *CorruptError) Unwrap() []error {
	if e.Err != nil {
		return []error{ErrCorrupt, e.Err}
	}
	return []error{ErrCorrupt}
}

// Corrupt builds a *CorruptError with Offset -1.
func Corrupt(structure, section, reason string) *CorruptError {
	return &CorruptError{Structure: structure, Section: section, Offset: -1, Reason: reason}
}

// WithOffset returns err with Offset set to off when err is a *CorruptError
// whose Offset is -1. The input is not modified; other errors are returned
// unchanged.
func WithOffset(err error, off int64) error {
	ce, ok := err.(*CorruptError) //nolint:errorlint // only the outermost error is annotated, never a wrapped one
	if !ok || ce == nil || ce.Offset != -1 {
		return err
	}
	c := *ce
	c.Offset = off
	return &c
}

// UnsupportedError reports a feature the library deliberately does not
// implement. It matches errors.ErrUnsupported.
type UnsupportedError struct {
	Feature  string // e.g. "virtual partition"
	Section  string // e.g. "UDF 2.50 2.2.8"
	Revision uint16 // BCD, e.g. 0x0201; 0 when the revision is not the reason
}

// Error implements error.
func (e *UnsupportedError) Error() string {
	s := "udf: unsupported " + e.Feature + " (" + e.Section + ")"
	if e.Revision != 0 {
		s += fmt.Sprintf(" (UDF revision %x.%02x)", e.Revision>>8, e.Revision&0xff)
	}
	return s
}

// Is reports whether target is errors.ErrUnsupported.
func (e *UnsupportedError) Is(target error) bool {
	return target == errors.ErrUnsupported
}
