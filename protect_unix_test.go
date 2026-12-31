//go:build !windows

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Never read a developer's actual key during tests.
func TestMain(m *testing.M) {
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

func TestVaultBinding(t *testing.T) {
	v := vault(t.TempDir())
	x := account{Client: "test", Refresh: "test-refresh", Identity: "mock"}
	if err := v.save("main", x); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(v.path("main"))
	if err != nil {
		t.Fatal(err)
	}
	if err = v.store("main", x, true); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(v.path("main"))
	if bytes.Equal(first, second) || bytes.Contains(second, []byte(x.Refresh)) {
		t.Fatal("expected randomized sealed record")
	}
	write(t, v.path("other"), string(first))
	if _, err = v.load("other"); err == nil {
		t.Fatal("accepted another alias")
	}
	for _, n := range []int{0, 8, len(first) - 1, len(first)} {
		data := bytes.Clone(first[:n])
		if n > 0 {
			data[n-1] ^= 1
		}
		write(t, v.path("main"), string(data))
		if _, err = v.load("main"); err == nil {
			t.Fatal("accepted damaged record", n)
		}
	}
}

func TestVaultKeySource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kiln.key")
	t.Setenv("KILN_KEY_FILE", "")
	t.Setenv("CREDENTIALS_DIRECTORY", dir)
	v := vault(t.TempDir())
	if err := v.save("main", account{}); err == nil {
		t.Fatal("missing key")
	}
	if _, err := os.Stat(v.path("main")); !os.IsNotExist(err) {
		t.Fatal("wrote without key")
	}
	for _, n := range []int{0, 16, 31, 33, 65} {
		write(t, path, strings.Repeat("k", n))
		if checkProtection() == nil {
			t.Fatal(n)
		}
	}
	write(t, path, strings.Repeat("k", 32))
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if checkProtection() == nil {
		t.Fatal("public key file accepted")
	}
	if err := os.Chmod(path, 0440); err != nil {
		t.Fatal(err)
	}
	if checkProtection() == nil {
		t.Fatal("group-readable key outside systemd")
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if err := checkProtection(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KILN_KEY_FILE", path+".missing")
	if checkProtection() == nil {
		t.Fatal("ignored explicit key")
	}
	p := filepath.Join(dir, "sample.uploading")
	write(t, p, "present")
	if _, err := readUpload(p, "test"); err == nil || os.IsNotExist(err) {
		t.Fatal("missing key treated as new upload")
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KILN_KEY_FILE", path+".link")
	if checkProtection() == nil {
		t.Fatal("followed symlink")
	}
}

func TestVaultMigration(t *testing.T) {
	cfg := isolateTransfers(t)
	v := vault(filepath.Join(cfg, configNamespace, "drive"))
	x := account{Client: "test", Refresh: "test-refresh", Identity: "id"}
	if err := v.save("other", x); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(x)
	write(t, v.path("main"), string(b))
	p, lock, err := uploadLock("test")
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	s := uploadState{SHA: "test-sha", Session: "private-session"}
	raw, _ := json.Marshal(s)
	write(t, p, string(raw))
	if _, err := v.load("main"); err == nil {
		t.Fatal("plaintext fallback")
	}
	t.Run("wrong-key", func(t *testing.T) {
		k := filepath.Join(t.TempDir(), "key")
		write(t, k, strings.Repeat("z", 32))
		t.Setenv("KILN_KEY_FILE", k)
		if _, err := migrateVault(v); err == nil {
			t.Fatal("mixed keys")
		}
		if prior, _ := os.ReadFile(v.path("main")); !bytes.Equal(prior, b) {
			t.Fatal("rewrote with wrong key")
		}
	})
	held, err := lockFile(v.path("main") + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	_, err = migrateVault(v)
	held.Close()
	if err == nil {
		t.Fatal("ignored active refresh lock")
	}
	for _, want := range []int{2, 0} {
		out, err := dispatch([]string{"mpm", "migrate-vault"})
		if err != nil || out.(map[string]int)["migrated"] != want {
			t.Fatal(out, err)
		}
	}
	if got, err := v.load("main"); err != nil || got != x {
		t.Fatal("account lost", err)
	}
	if got, err := readUpload(p, s.SHA); err != nil || got.Session != s.Session {
		t.Fatal("resume lost", err)
	}
	if data, _ := os.ReadFile(p); bytes.Contains(data, []byte(s.Session)) {
		t.Fatal("plaintext session")
	}
	write(t, v.path("broken"), "{bad}")
	if _, err := migrateVault(v); err == nil {
		t.Fatal("migrated invalid JSON")
	}
	if data, _ := os.ReadFile(v.path("broken")); string(data) != "{bad}" {
		t.Fatal("damaged original")
	}
}

func BenchmarkVaultLoad(b *testing.B) {
	v := vault(b.TempDir())
	x := account{Client: "mock", Refresh: strings.Repeat("r", 1024), Identity: "id"}
	if err := v.save("main", x); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := v.load("main"); err != nil {
			b.Fatal(err)
		}
	}
}
