//go:build !no_google

package google

import (
	"encoding/json"
	"fmt"
	"github.com/waslesy/mpm/core"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTrashScope(t *testing.T) {
	var deletes atomic.Int32
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /drive/v3/about":
			fmt.Fprint(w, `{"user":{"permissionId":"person"},"storageQuota":{"usageInDriveTrash":"123"}}`)
		case "DELETE /drive/v3/files/trash":
			if r.URL.Query().Has("driveId") {
				t.Error("unexpected shared drive")
			}
			if deletes.Add(1) == 1 {
				w.WriteHeader(204)
			} else {
				w.WriteHeader(503)
			}
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
		}
	})
	a, e := driveTrash(t.Context(), c.s, "main", "person", false)
	if e != nil || a.(map[string]any)["trashBytesBefore"] != int64(123) || deletes.Load() != 0 {
		t.Fatal(a, e)
	}
	if _, e = driveTrash(t.Context(), c.s, "main", "other", true); e == nil || deletes.Load() != 0 {
		t.Fatal("identity mismatch")
	}
	if _, e = driveTrash(t.Context(), c.s, "main", "person", true); e != nil || deletes.Load() != 1 {
		t.Fatal(e)
	}
	if _, e = driveTrash(t.Context(), c.s, "main", "person", true); e == nil || deletes.Load() != 2 {
		t.Fatal("retry or false success")
	}
}
func TestTrashGuards(t *testing.T) {
	v := core.Vault(t.TempDir())
	for _, name := range []string{"bd", "main"} {
		x := core.Account{Identity: "fixture", Refresh: "dummy", Client: "demo", ReadOnly: true}
		if name == "bd" {
			x.Provider = "baidu"
		}
		if e := v.Save(name, x); e != nil {
			t.Fatal(e)
		}
	}
	for _, a := range [][]string{nil, {"main", "--confirm"}, {"main", "--confirm", "other"}, {"main", "--yes", "main"}, {"bd"}, {"MAIN", "--confirm", "main"}} {
		_, e := v.EmptyTrash(t.Context(), a)
		if e == nil || len(a) == 3 && a[0] == "MAIN" && !strings.Contains(e.Error(), "read-only") {
			t.Fatal(a, e)
		}
	}
}

func TestDriveRemoveOne(t *testing.T) {
	var changes atomic.Int32
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /drive/v3/files":
			fmt.Fprint(w, `{"files":[{"id":"target","name":"x","mimeType":"text/plain"}]}`)
		case "GET /drive/v3/files/target":
			fmt.Fprintf(w, `{"id":"target","name":"x","mimeType":"text/plain","ownedByMe":true,"trashed":%t}`, changes.Load() > 0)
		case "PATCH /drive/v3/files/target":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["trashed"] != true {
				t.Error("unexpected mutation")
			}
			changes.Add(1)
			fmt.Fprint(w, `{"id":"target","trashed":true}`)
		default:
			t.Error("unexpected endpoint")
			w.WriteHeader(400)
		}
	})
	req, _ := core.ParseFileRequest([]string{"remove", "aa:/x"})
	out, err := c.removeOne(req)
	if err != nil || out.(map[string]any)["confirm"] != "aa:id:target" || changes.Load() != 0 {
		t.Fatal(err)
	}
	req.Args = append(req.Args, "--confirm", "aa:id:stale")
	if _, err := c.removeOne(req); err == nil || changes.Load() != 0 {
		t.Fatal("stale id accepted")
	}
	req.Args[3] = "aa:id:target"
	out, err = c.removeOne(req)
	if err != nil || out.(map[string]any)["trashed"] != true || changes.Load() != 1 {
		t.Fatal(err)
	}
}
