//go:build !windows

package testutil

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

// Never read a developer's actual key during tests.
func Main(m *testing.M) {
	if os.Getenv("KILN_TEST_UPLOAD_EP") != "" {
		// The restart test must reuse the parent test's disposable key.
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "kiln-test-key-")
	if err != nil {
		panic(err)
	}
	key := make([]byte, 32)
	rand.Read(key)
	path := filepath.Join(dir, "kiln.key")
	if err = os.WriteFile(path, key, 0600); err != nil {
		panic(err)
	}
	os.Setenv("KILN_KEY_FILE", path)
	os.Unsetenv("CREDENTIALS_DIRECTORY")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
