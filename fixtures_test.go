package udf

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gizzlepox/udf/internal/skel"
	"github.com/gizzlepox/udf/internal/skelgen"
)

// fixtureNames are the skeleton fixtures of design 11.1, one per authoring
// implementation.
var fixtureNames = []string{"dvd102_apple", "dvd102_vso", "bd250_imgburn", "bd250_winiso"}

// openFixture loads testdata/fixtures/<name>.skel.gz.
func openFixture(t testing.TB, name string) *skel.Image {
	t.Helper()
	im, err := skel.Load(filepath.Join("testdata", "fixtures", name+".skel.gz"))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return im
}

// expectedListing loads testdata/expected/<name>.txt, the 7-Zip listing of
// the fixture.
func expectedListing(t testing.TB, name string) skelgen.Listing {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "expected", name+".txt"))
	if err != nil {
		t.Fatalf("expected listing %s: %v", name, err)
	}
	defer f.Close()
	l, err := skelgen.ParseListing(f)
	if err != nil {
		t.Fatalf("expected listing %s: %v", name, err)
	}
	return l
}

func TestFixtures_Present(t *testing.T) {
	for _, name := range fixtureNames {
		t.Run(name, func(t *testing.T) {
			im := openFixture(t, name)
			l := expectedListing(t, name)
			if l.Fixture != name {
				t.Errorf("listing names fixture %q", l.Fixture)
			}
			if im.Size != l.ImageSize {
				t.Errorf("fixture size %d, listing header %d", im.Size, l.ImageSize)
			}
			if len(l.Entries) == 0 {
				t.Error("empty listing")
			}
		})
	}
}
