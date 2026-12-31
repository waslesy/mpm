package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShareIsolation(t *testing.T) {
	dir := isolateTransfers(t)
	t.Setenv("KILN_GOOGLE_CLIENT", filepath.Join(dir, "private.json"))
	t.Setenv("KILN_MPM_GOOGLE_CLIENT", "")
	private := vault(filepath.Join(dir, "Kiln", "drive"))
	if e := os.MkdirAll(string(private), 0700); e != nil {
		t.Fatal(e)
	}
	write(t, private.path("test"), "dummy")
	a, e := dispatch([]string{"mpm", "accounts"})
	if e != nil || len(a.([]string)) != 0 {
		t.Fatal("private alias visible")
	}
	if p := storagePlugins["google"]; p != nil {
		info := p.clientInfo()
		if info["environmentOverride"] || info["bundled"] {
			t.Fatal("unexpected inherited app")
		}
	}
	for _, args := range [][]string{{"worker", "test"}, {"stoke", "status", "test"}, {"mpm", "stoke"}} {
		if _, e = dispatch(args); e == nil {
			t.Fatal(args)
		}
	}
	p, e := uploadPath("test")
	if e != nil || filepath.Dir(p) != filepath.Join(dir, "Kiln-MPM", "uploads") {
		t.Fatal("shared transfer state")
	}
}
