//go:build !no_baidu

package baidu

import (
	"fmt"
	"github.com/waslesy/mpm/core"
	"net/http"
	"testing"
)

func TestCompareBaiduIDAndBlocks(t *testing.T) {
	id := 42
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("dlink") == "1" {
			t.Fatal("unexpected media request")
		}
		if r.Method == "GET" {
			fmt.Fprint(w, `{"list":[{"path":"/apps/Kiln/a","fs_id":42,"size":3,"isdir":0,"md5":"cloud-only"}]}`)
			return
		}
		if r.FormValue("blocks") != "1" || r.FormValue("target") != `["/apps/Kiln/a"]` {
			t.Fatal("expected blocks by path")
		}
		fmt.Fprintf(w, `{"info":[{"path":"/apps/Kiln/a","fs_id":%d,"size":3,"isdir":0,"block_list":["900150983cd24fb0d6963f7d28e17f72"]}]}`, id)
	})
	r := core.Remote{ID: "42"}
	o, e := b.compareFS().Stat(r, true)
	if e != nil || len(o.Blocks) != 1 || o.SHA256 != "" {
		t.Fatal(o, e)
	}
	id++
	if _, e = b.compareFS().Stat(r, true); e == nil {
		t.Fatal("accepted another ID")
	}
}
