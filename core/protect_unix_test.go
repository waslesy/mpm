//go:build !windows

package core

import (
	"bytes"
	"github.com/waslesy/mpm/internal/testutil"

	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVaultBinding(t *testing.T) {
	v := Vault(t.TempDir())
	x := Account{Client: "test", Refresh: "test-refresh", Identity: "mock"}
	if err := v.Save("main", x); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(v.Path("main"))
	if err != nil {
		t.Fatal(err)
	}
	if err = v.Store("main", x, true); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(v.Path("main"))
	if bytes.Equal(first, second) || bytes.Contains(second, []byte(x.Refresh)) {
		t.Fatal("expected randomized sealed record")
	}
	testutil.Write(t, v.Path("other"), string(first))
	if _, err = v.Load("other"); err == nil {
		t.Fatal("accepted another alias")
	}
	for _, n := range []int{0, 8, len(first) - 1, len(first)} {
		data := bytes.Clone(first[:n])
		if n > 0 {
			data[n-1] ^= 1
		}
		testutil.Write(t, v.Path("main"), string(data))
		if _, err = v.Load("main"); err == nil {
			t.Fatal("accepted damaged record", n)
		}
	}
}

func TestVaultKeySource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kiln.key")
	t.Setenv("KILN_KEY_FILE", "")
	t.Setenv("CREDENTIALS_DIRECTORY", dir)
	v := Vault(t.TempDir())
	if err := v.Save("main", Account{}); err == nil {
		t.Fatal("missing key")
	}
	if _, err := os.Stat(v.Path("main")); !os.IsNotExist(err) {
		t.Fatal("wrote without key")
	}
	for _, n := range []int{0, 16, 31, 33, 65} {
		testutil.Write(t, path, strings.Repeat("k", n))
		if checkProtection() == nil {
			t.Fatal(n)
		}
	}
	testutil.Write(t, path, strings.Repeat("k", 32))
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
	testutil.Write(t, p, "present")
	if _, err := ReadUpload(p, "test"); err == nil || os.IsNotExist(err) {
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
	cfg := testutil.IsolateTransfers(t)
	v := Vault(filepath.Join(cfg, ConfigNamespace, "drive"))
	x := Account{Client: "test", Refresh: "test-refresh", Identity: "id"}
	if err := v.Save("other", x); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(x)
	testutil.Write(t, v.Path("main"), string(b))
	p, lock, err := UploadLock("test")
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	s := UploadState{SHA: "test-sha", Session: "private-session"}
	raw, _ := json.Marshal(s)
	testutil.Write(t, p, string(raw))
	if _, err := v.Load("main"); err == nil {
		t.Fatal("plaintext fallback")
	}
	t.Run("wrong-key", func(t *testing.T) {
		k := filepath.Join(t.TempDir(), "key")
		testutil.Write(t, k, strings.Repeat("z", 32))
		t.Setenv("KILN_KEY_FILE", k)
		if _, err := migrateVault(v); err == nil {
			t.Fatal("mixed keys")
		}
		if prior, _ := os.ReadFile(v.Path("main")); !bytes.Equal(prior, b) {
			t.Fatal("rewrote with wrong key")
		}
	})
	held, err := LockFile(v.Path("main") + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	_, err = migrateVault(v)
	held.Close()
	if err == nil {
		t.Fatal("ignored active refresh lock")
	}
	for _, want := range []int{2, 0} {
		out, err := Dispatch([]string{"mpm", "migrate-vault"})
		if err != nil || out.(map[string]int)["migrated"] != want {
			t.Fatal(out, err)
		}
	}
	if got, err := v.Load("main"); err != nil || got != x {
		t.Fatal("account lost", err)
	}
	if got, err := ReadUpload(p, s.SHA); err != nil || got.Session != s.Session {
		t.Fatal("resume lost", err)
	}
	if data, _ := os.ReadFile(p); bytes.Contains(data, []byte(s.Session)) {
		t.Fatal("plaintext session")
	}
	testutil.Write(t, v.Path("broken"), "{bad}")
	if _, err := migrateVault(v); err == nil {
		t.Fatal("migrated invalid JSON")
	}
	if data, _ := os.ReadFile(v.Path("broken")); string(data) != "{bad}" {
		t.Fatal("damaged original")
	}
}

func BenchmarkVaultLoad(b *testing.B) {
	v := Vault(b.TempDir())
	x := Account{Client: "mock", Refresh: strings.Repeat("r", 1024), Identity: "id"}
	if err := v.Save("main", x); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := v.Load("main"); err != nil {
			b.Fatal(err)
		}
	}
}
