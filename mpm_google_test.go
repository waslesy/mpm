//go:build !no_google

package main

import (
	"errors"
	"testing"
)

func TestNoPrivateClientFallback(t *testing.T) {
	t.Setenv("KILN_GOOGLE_CLIENT", "private.json")
	t.Setenv(googleClientEnv, "")
	if _, e := vault(t.TempDir()).loginClient(""); !errors.Is(e, noDesktopClient) {
		t.Fatal(e)
	}
}
