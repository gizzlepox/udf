package udf

import "github.com/gizzlepox/udf/internal/udferr"

// ErrNotUDF reports that the image is not a UDF volume.
var ErrNotUDF = udferr.ErrNotUDF

// ErrCorrupt is matched by every error caused by a corrupt volume.
var ErrCorrupt = udferr.ErrCorrupt

// CorruptError describes a structure that failed verification.
type CorruptError = udferr.CorruptError

// UnsupportedError reports a feature the library does not implement.
type UnsupportedError = udferr.UnsupportedError
