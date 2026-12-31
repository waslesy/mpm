package core

import (
	"github.com/waslesy/mpm/internal/testutil"
	"os"
	"path/filepath"
	"testing"
)

func TestShareIsolation(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	t.Setenv("KILN_GOOGLE_CLIENT", filepath.Join(dir, "private.json"))
	t.Setenv("KILN_MPM_GOOGLE_CLIENT", "")
	private := Vault(filepath.Join(dir, "Kiln", "drive"))
	if e := os.MkdirAll(string(private), 0700); e != nil {
		t.Fatal(e)
	}
	testutil.Write(t, private.Path("test"), "dummy")
	a, e := Dispatch([]string{"mpm", "accounts"})
	if e != nil || len(a.([]string)) != 0 {
		t.Fatal("private alias visible")
	}
	if p := StoragePlugins["google"]; p != nil {
		info := p.ClientInfo()
		if info["environmentOverride"] || info["bundled"] {
			t.Fatal("unexpected inherited app")
		}
	}
	for _, args := range [][]string{{"worker", "test"}, {"stoke", "status", "test"}, {"mpm", "stoke"}} {
		if _, e = Dispatch(args); e == nil {
			t.Fatal(args)
		}
	}
	p, e := UploadPath("test")
	if e != nil || filepath.Dir(p) != filepath.Join(dir, "Kiln-MPM", "uploads") {
		t.Fatal("shared transfer state")
	}
}
