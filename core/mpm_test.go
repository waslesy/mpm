package core

import (
	"github.com/waslesy/mpm/internal/testutil"
	"os"
	"path/filepath"
	"testing"
)

func TestLock(t *testing.T) {
	t.Chdir(t.TempDir())
	testutil.Write(t, "a", "1")
	testutil.Write(t, "b", "2")
	x, e := lock("@Ab/C:D", []string{"a", "b"})
	if e != nil {
		t.Fatal(e)
	}
	y, e := lock("@ab/c:d", []string{"b", "a"})
	if e != nil || sum(x) != sum(y) {
		t.Fatal(e, y)
	}
	for _, p := range []string{"../x", "a/../b"} {
		if _, e = lock("@ab/c:d", []string{p}); e == nil {
			t.Fatal(p)
		}
	}
}
func TestScan(t *testing.T) {
	t.Chdir(t.TempDir())
	testutil.Write(t, "a.pt", "foo")
	testutil.Write(t, "b.pt", "foo")
	testutil.Write(t, "c.pt", "bar")
	testutil.Write(t, "d.pt", "four")
	if e := os.Link("a.pt", "alias.pt"); e != nil {
		t.Fatal(e)
	}
	r, e := scan([]string{"."})
	if e != nil || r.Aliases != 1 || r.LogicalBytes != 16 || r.DistinctFileBytes != 13 || r.DuplicateBytes != 3 || r.Files[4].SHA256 != "" {
		t.Fatal(e, r)
	}
}
func TestScanAliasOnlyAndOverlappingRoots(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "A.bin")
	testutil.Write(t, p, "weight")
	if err := os.Link(p, filepath.Join(dir, "B.pt")); err != nil {
		t.Fatal(err)
	}
	r, err := scan([]string{dir, dir, p})
	if err != nil || len(r.Files) != 2 || r.Aliases != 1 || r.Files[1].AliasOf != p || r.Files[0].SHA256 != "" || r.DistinctFileBytes != 6 || r.DuplicateBytes != 0 {
		t.Fatal(r, err)
	}
}
