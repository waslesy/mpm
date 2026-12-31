package core

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/waslesy/mpm/internal/testutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelVersions(t *testing.T) {
	root := t.TempDir()
	t.Chdir(t.TempDir())
	file := filepath.Join(root, "Model.pt")
	testutil.Write(t, file, "abc")
	id := "@User/Model:V1"
	args := []string{id, root, "Model.pt"}
	for range 2 {
		if _, e := versionCommand("record", args); e != nil {
			t.Fatal(e)
		}
	}
	path := "manifests/user/model/v1.json"
	first, e := os.ReadFile(path)
	var stored versionLock
	if e != nil || loadVersion(path, &stored) != nil || len(stored.Manifest.Files) != 1 || stored.Manifest.Files[0].Path != "Model.pt" {
		t.Fatal("expected portable manifest", e)
	}
	args[0] = "@user/model:v1"
	if _, e = versionCommand("verify", args[:2]); e != nil {
		t.Fatal(e)
	}
	testutil.Write(t, file, "def")
	if _, e = versionCommand("verify", args[:2]); e == nil {
		t.Fatal("same size corruption")
	}
	if _, e = versionCommand("record", args); e == nil {
		t.Fatal("overwritten version")
	}
	second, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(first, second) {
		t.Fatal("manifest changed")
	}
	testutil.Write(t, path, "{}")
	if _, e = versionCommand("verify", args[:2]); e == nil {
		t.Fatal("bad manifest")
	}
	args[2] = "../escape.pt"
	args[0] = "@user/model:v2"
	if _, e = versionCommand("record", args); e == nil {
		t.Fatal("traversal")
	}
}
func TestRestoreFromGit(t *testing.T) {
	t.Chdir(t.TempDir())
	git := func(args ...string) string {
		out, e := exec.Command("git", args...).CombinedOutput()
		if e != nil {
			t.Fatal(e, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	testutil.Write(t, "M.bin", "first")
	id := "@Owner/Model:V1"
	if _, e := versionCommand("record", []string{id, ".", "M.bin"}); e != nil {
		t.Fatal(e)
	}
	git("add", "manifests")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "manifest")
	if git("ls-files") != "manifests/owner/model/v1.json" {
		t.Fatal("weight tracked")
	}
	testutil.Write(t, "manifests/owner/model/v1.json", "{}")
	args := []string{id, "M.bin", "Bd:/镜像/m", "new.bin", "--ref", "HEAD"}
	calls := 0
	cp := func(a []string) (any, error) {
		calls++
		if a[1] != args[2] || a[3] != "--sha256" || a[4] != fmt.Sprintf("%x", sha256.Sum256([]byte("first"))) {
			t.Fatal(a)
		}
		return nil, nil
	}
	if _, e := restoreVersion(args, cp); e != nil {
		t.Fatal(e)
	}
	args[1] = "m.bin"
	if _, e := restoreVersion(args, cp); e == nil || calls != 1 {
		t.Fatal("wrong case")
	}
	args[5] = "--help"
	if _, e := restoreVersion(args, cp); e == nil {
		t.Fatal("invalid revision")
	}
}
