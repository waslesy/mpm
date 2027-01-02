//go:build !no_google

package google

import (
	"fmt"
	"github.com/waslesy/mpm/core"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareGoogleNoMedia(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") == "media" {
			t.Error("unexpected file download")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"abc","name":"m","size":"3","sha256Checksum":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}`)
	})
	p := filepath.Join(t.TempDir(), "m")
	if e := os.WriteFile(p, []byte("abc"), 0600); e != nil {
		t.Fatal(e)
	}
	req, e := core.ParseFileRequest([]string{"compare", p, "gd:id:abc"})
	if e != nil {
		t.Fatal(e)
	}
	report, e := c.compareFS().Run(t.Context(), req)
	if e != nil || !report.ContentMatch || report.Files[0].Method != "sha256" || report.Downloaded != 0 {
		t.Fatal(report, e)
	}
}
