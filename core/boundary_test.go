package core

import (
	"github.com/waslesy/mpm/internal/testutil"
	"path/filepath"
	"testing"
)

func TestLoginUnknownArguments(t *testing.T) {
	testutil.IsolateTransfers(t)
	for _, arg := range []string{"unexpected", "--wrong"} {
		if _, e := DriveCLI([]string{"login", "google", "demo", arg}); e == nil {
			t.Fatal(arg)
		}
	}
}
func TestReleaseConsistency(t *testing.T) {
	d := t.TempDir()
	testutil.Write(t, filepath.Join(d, "x"), "a")
	for _, id := range []string{"@demo/name.:v1", "@demo./name:v1", "@demo/name:v1."} {
		if _, e := lockAt(d, id, []string{"x"}); e == nil {
			t.Error("non-portable lock", id)
		}
	}
}
