//go:build !no_google

package google

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/waslesy/mpm/core"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestLocalThroughput(t *testing.T) {
	if os.Getenv("KILN_BENCH") != "1" {
		t.Skip("set KILN_BENCH=1 for local 256 MiB transfers")
	}
	dir := t.TempDir()
	for _, v := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(v, dir)
	}
	data := bytes.Repeat([]byte("12345678"), 32<<20)
	p := filepath.Join(dir, "sample.bin")
	if e := os.WriteFile(p, data, 0600); e != nil {
		t.Fatal(e)
	}
	h := sha256.Sum256(data)
	rec := fmt.Sprintf(`{"id":"X","name":"sample.bin","size":"%d","sha256Checksum":"%x"}`, len(data), h)
	var total int64
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v3/files":
			fmt.Fprint(w, `{"files":[]}`)
		case "/drive/v3/files/generateIds":
			fmt.Fprint(w, `{"ids":["X"]}`)
		case "/drive/v3/files/X":
			if r.URL.Query().Get("alt") == "media" {
				w.Write(data)
			} else {
				fmt.Fprint(w, rec)
			}
		case "/upload/drive/v3/files":
			if r.URL.Query().Get("upload_id") == "" {
				total = 0
				w.Header().Set("Location", "http://"+r.Host+r.URL.Path+"?upload_id=abc")
				return
			}
			n, _ := io.Copy(io.Discard, r.Body)
			total += n
			if total == int64(len(data)) {
				fmt.Fprint(w, rec)
				return
			}
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", total-1))
			w.WriteHeader(308)
		default:
			w.WriteHeader(404)
		}
	})
	c.client = http.DefaultClient
	c.identity = "user"
	for i := range 3 {
		for _, up := range []bool{true, false} {
			var a, b runtime.MemStats
			runtime.ReadMemStats(&a)
			start := time.Now()
			var e error
			if up {
				_, e = c.upload(p, core.Remote{Dir: true, Account: "main"})
			} else {
				_, e = c.download(core.Remote{ID: "X", Account: "main"}, filepath.Join(dir, fmt.Sprint(i)))
			}
			dt := time.Since(start).Seconds()
			if e != nil {
				t.Fatal(e)
			}
			runtime.ReadMemStats(&b)
			fmt.Printf("up=%t run=%d MiB/s=%.2f allocMiB=%.2f\n", up, i, 256/dt, float64(b.TotalAlloc-a.TotalAlloc)/1048576)
		}
	}
}
