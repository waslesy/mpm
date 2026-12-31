package main

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestLock(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "a", "1")
	write(t, "b", "2")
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
	write(t, "a.pt", "foo")
	write(t, "b.pt", "foo")
	write(t, "c.pt", "bar")
	write(t, "d.pt", "four")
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
	write(t, p, "weight")
	if err := os.Link(p, filepath.Join(dir, "B.pt")); err != nil {
		t.Fatal(err)
	}
	r, err := scan([]string{dir, dir, p})
	if err != nil || len(r.Files) != 2 || r.Aliases != 1 || r.Files[1].AliasOf != p || r.Files[0].SHA256 != "" || r.DistinctFileBytes != 6 || r.DuplicateBytes != 0 {
		t.Fatal(r, err)
	}
}

func isolateTransfers(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, v := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(v, dir)
	}
	return dir
}
