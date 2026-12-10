package udferr

import (
	"errors"
	"io"
	"testing"
)

func TestCorruptError_Message(t *testing.T) {
	tests := []struct {
		name string
		err  *CorruptError
		want string
	}{
		{
			"no offset", Corrupt("File Entry", "ECMA-167 4/14.9", "bad tag"),
			"udf: corrupt File Entry (ECMA-167 4/14.9): bad tag",
		},
		{
			"offset", &CorruptError{Structure: "File Entry", Section: "ECMA-167 4/14.9", Offset: 4096, Reason: "bad tag"},
			"udf: corrupt File Entry at byte 4096 (ECMA-167 4/14.9): bad tag",
		},
		{
			"offset zero", &CorruptError{Structure: "AVDP", Section: "ECMA-167 3/10.2", Offset: 0, Reason: "bad"},
			"udf: corrupt AVDP at byte 0 (ECMA-167 3/10.2): bad",
		},
		{
			"cause", &CorruptError{Structure: "File Entry", Section: "ECMA-167 4/14.9", Offset: 8, Reason: "short", Err: io.ErrUnexpectedEOF},
			"udf: corrupt File Entry at byte 8 (ECMA-167 4/14.9): short: unexpected EOF",
		},
		{
			"cause no offset", &CorruptError{Structure: "X", Section: "S", Offset: -1, Reason: "r", Err: io.EOF},
			"udf: corrupt X (S): r: EOF",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Fatalf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCorruptError_Is(t *testing.T) {
	plain := Corrupt("X", "S", "r")
	if !errors.Is(plain, ErrCorrupt) {
		t.Error("plain error is not ErrCorrupt")
	}
	if errors.Is(plain, io.ErrUnexpectedEOF) {
		t.Error("plain error must not match io.ErrUnexpectedEOF")
	}
	if errors.Is(plain, ErrNotUDF) {
		t.Error("corrupt must not match ErrNotUDF")
	}
	withCause := &CorruptError{Structure: "X", Section: "S", Offset: -1, Reason: "r", Err: io.ErrUnexpectedEOF}
	if !errors.Is(withCause, ErrCorrupt) || !errors.Is(withCause, io.ErrUnexpectedEOF) {
		t.Error("error with cause must match ErrCorrupt and the cause")
	}
	if n := len(plain.Unwrap()); n != 1 {
		t.Errorf("Unwrap len = %d, want 1", n)
	}
	if n := len(withCause.Unwrap()); n != 2 {
		t.Errorf("Unwrap len = %d, want 2", n)
	}
}

func TestWithOffset(t *testing.T) {
	orig := Corrupt("X", "S", "r")
	got := WithOffset(orig, 512)
	var ce *CorruptError
	if !errors.As(got, &ce) {
		t.Fatalf("WithOffset returned %T", got)
	}
	if ce.Offset != 512 {
		t.Errorf("Offset = %d, want 512", ce.Offset)
	}
	if orig.Offset != -1 {
		t.Errorf("input mutated: Offset = %d", orig.Offset)
	}
	if ce == orig {
		t.Error("expected a copy")
	}

	again := WithOffset(got, 1024)
	var ce2 *CorruptError
	if !errors.As(again, &ce2) || ce2.Offset != 512 {
		t.Error("offset already set must not be overwritten")
	}

	other := errors.New("other")
	if WithOffset(other, 5) != other { //nolint:errorlint // identity of the returned error is what is tested
		t.Error("non-corrupt error must be returned unchanged")
	}
	if WithOffset(nil, 5) != nil {
		t.Error("nil must stay nil")
	}
}

func TestUnsupportedError_Message(t *testing.T) {
	e := &UnsupportedError{Feature: "virtual partition", Section: "UDF 2.50 2.2.8"}
	if got, want := e.Error(), "udf: unsupported virtual partition (UDF 2.50 2.2.8)"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	e.Revision = 0x0201
	if got, want := e.Error(), "udf: unsupported virtual partition (UDF 2.50 2.2.8) (UDF revision 2.01)"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	e.Revision = 0x0150
	if got, want := e.Error(), "udf: unsupported virtual partition (UDF 2.50 2.2.8) (UDF revision 1.50)"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestUnsupportedError_IsErrUnsupported(t *testing.T) {
	var err error = &UnsupportedError{Feature: "f", Section: "s"}
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Error("must match errors.ErrUnsupported")
	}
	if errors.Is(err, ErrCorrupt) {
		t.Error("must not match ErrCorrupt")
	}
}
