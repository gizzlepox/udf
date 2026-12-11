package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzlepox/udf/internal/udftest"
)

func imagePath(t *testing.T) string {
	t.Helper()
	im, _, err := udftest.Build(udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "a.txt", Data: []byte("hello")},
		udftest.Dir{Name: "sub", Children: []udftest.Node{udftest.File{Name: "b.bin", Data: []byte{0, 1, 2}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "image.udf")
	if err := im.WriteFile(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func invoke(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := run(args, &out, &stderr)
	return code, out.String(), stderr.String()
}

func TestList(t *testing.T) {
	code, out, err := invoke(t, imagePath(t))
	if code != 0 || err != "" || !strings.Contains(out, "a.txt\t5\n") || !strings.Contains(out, "sub/\t-\n") || !strings.Contains(out, "sub/b.bin\t3\n") {
		t.Fatalf("got %d %q %q", code, out, err)
	}
}

func TestListSHA256(t *testing.T) {
	code, out, stderr := invoke(t, "-sha256", imagePath(t))
	want := fmt.Sprintf("%x", sha256.Sum256([]byte("hello")))
	if code != 0 || stderr != "" || !strings.Contains(out, "a.txt\t5\t"+want) || !strings.Contains(out, "sub/\t-\t-\n") {
		t.Fatalf("got %d %q %q", code, out, stderr)
	}
}

func TestCat(t *testing.T) {
	code, out, stderr := invoke(t, "-cat", "a.txt", imagePath(t))
	if code != 0 || out != "hello" || stderr != "" {
		t.Fatalf("got %d %q %q", code, out, stderr)
	}
}

func TestInfo(t *testing.T) {
	code, out, stderr := invoke(t, "-info", imagePath(t))
	if code != 0 || stderr != "" || !strings.Contains(out, "VolumeID: UDFTEST\n") || !strings.Contains(out, "BlockSize: 2048\n") {
		t.Fatalf("got %d %q %q", code, out, stderr)
	}
}

func TestSubtree(t *testing.T) {
	code, out, stderr := invoke(t, imagePath(t), "sub")
	if code != 0 || stderr != "" || !strings.Contains(out, "sub/\t-\n") || !strings.Contains(out, "sub/b.bin\t3\n") || strings.Contains(out, "a.txt") {
		t.Fatalf("got %d %q %q", code, out, stderr)
	}
}

func TestUsage(t *testing.T) {
	code, _, stderr := invoke(t)
	if code != 2 || !strings.HasPrefix(stderr, "udfls: ") {
		t.Fatalf("got %d %q", code, stderr)
	}
}

func TestNotUDF(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad")
	if err := os.WriteFile(p, []byte("not udf"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := invoke(t, p)
	if code != 1 || !strings.HasPrefix(stderr, "udfls: ") {
		t.Fatalf("got %d %q", code, stderr)
	}
}

func TestRealTimeOptIn(t *testing.T) {
	im, _, err := udftest.Build(udftest.Spec{Root: udftest.Dir{Children: []udftest.Node{
		udftest.File{Name: "rt", FileType: 249, Data: []byte("real-time")},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "image.udf")
	if err := im.WriteFile(p); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := invoke(t, "-real-time", "-cat", "rt", p)
	if code != 0 || out != "real-time" || stderr != "" {
		t.Fatalf("got %d %q %q", code, out, stderr)
	}
}
