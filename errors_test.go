package udf

import (
	"errors"
	"testing"

	"github.com/gizzlepox/udf/internal/udferr"
)

func TestRootAliases(t *testing.T) {
	if ErrNotUDF != udferr.ErrNotUDF || ErrCorrupt != udferr.ErrCorrupt { //nolint:errorlint // identity of the sentinels is what is tested
		t.Error("root sentinels are not the udferr ones")
	}
	var c error = &CorruptError{Structure: "X", Section: "S", Offset: -1, Reason: "r"}
	var ic *udferr.CorruptError
	if !errors.As(c, &ic) || !errors.Is(c, ErrCorrupt) {
		t.Error("CorruptError alias mismatch")
	}
	var u error = &UnsupportedError{Feature: "f", Section: "s"}
	var iu *udferr.UnsupportedError
	if !errors.As(u, &iu) {
		t.Error("UnsupportedError alias mismatch")
	}
}
