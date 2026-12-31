package core

import (
	"github.com/waslesy/mpm/internal/testutil"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCapabilities(t *testing.T) {
	for id, ops := range storageCapabilities() {
		if slices.Contains(ops, "empty-trash") != (id == "google") || slices.Contains(ops, "progress") != (id == "baidu") {
			t.Fatal(id, ops)
		}
	}
	for _, op := range []string{"empty-trash", "progress"} {
		found := false
		for _, ops := range storageCapabilities() {
			found = found || slices.Contains(ops, op)
		}
		if strings.Contains(DriveHelp(), op) != found {
			t.Fatal(op)
		}
	}
	if _, e := storageFor(Account{Provider: "missing"}); e == nil {
		t.Fatal("unexpected provider fallback")
	}
}
func TestOldDownloadKey(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	dst := filepath.Join(dir, "x")
	for _, rev := range []string{"R1", "baidu:md5:42"} {
		f := DownloadFile{ID: "obj", Size: 8 << 20, Revision: rev}
		tmp, release, e := OpenPartial(dst, "acc", f)
		if e != nil {
			t.Fatal(e)
		}
		k := sum([]any{"acc", "obj", rev, int64(8 << 20), "", dst})
		_, e = os.Stat(filepath.Join(dir, ConfigNamespace, "downloads", k))
		tmp.Close()
		release(true)
		if e != nil {
			t.Fatal(e)
		}
	}
}
