//go:build !no_google

package google

import (
	"errors"
	"github.com/waslesy/mpm/core"
	"testing"
)

func TestNoPrivateClientFallback(t *testing.T) {
	t.Setenv("KILN_GOOGLE_CLIENT", "private.json")
	t.Setenv(core.GoogleClientEnv, "")
	if _, e := loginClient(core.Vault(t.TempDir()), ""); !errors.Is(e, noDesktopClient) {
		t.Fatal(e)
	}
}
