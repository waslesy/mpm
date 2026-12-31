//go:build !no_google

package google

import (
	"crypto/sha256"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/testutil"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Supply an external local safetensors fixture; the loopback server never contacts a cloud provider.
func TestLargeModelResume(t *testing.T) {
	src := os.Getenv("KILN_LARGE_FIXTURE")
	if src == "" {
		t.Skip("set KILN_LARGE_FIXTURE to a local file larger than 4 GiB + 64 MiB")
	}
	dir := testutil.IsolateTransfers(t)
	file, e := os.Open(src)
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	st, e := file.Stat()
	if e != nil {
		t.Fatal(e)
	}
	size := st.Size()
	if size <= 4<<30+64<<20 {
		t.Fatal("fixture too small")
	}
	want, e := core.Digest(src)
	if e != nil {
		t.Fatal(e)
	}
	const cut = 4<<30 + 13
	var sent, probes, gets atomic.Int64
	var confirmed int64
	hash := sha256.New()
	rec := fmt.Sprintf(`{"id":"obj","name":"model.safetensors","size":"%d","sha256Checksum":"%s"}`, size, want)
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v3/files":
			fmt.Fprint(w, `{"files":[]}`)
		case "/drive/v3/files/generateIds":
			fmt.Fprint(w, `{"ids":["obj"]}`)
		case "/drive/v3/files/obj":
			if r.URL.Query().Get("alt") != "media" {
				fmt.Fprint(w, rec)
				return
			}
			if gets.Add(1) == 1 {
				w.Header().Set("Content-Length", fmt.Sprint(size))
				io.CopyN(w, io.NewSectionReader(file, 0, cut), cut)
				return
			}
			if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", cut) {
				t.Error("prefix requested twice")
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", cut, size-1, size))
			w.WriteHeader(206)
			io.Copy(w, io.NewSectionReader(file, cut, size-cut))
		case "/upload/drive/v3/files":
			if r.Method == "POST" {
				w.Header().Set("Location", "http://"+r.Host+r.URL.Path+"?upload_id=fixture")
				return
			}
			cr := r.Header.Get("Content-Range")
			if strings.HasPrefix(cr, "bytes */") {
				probes.Add(1)
			} else {
				if !strings.HasPrefix(cr, fmt.Sprintf("bytes %d-", confirmed)) {
					t.Error("wrong offset")
					w.WriteHeader(400)
					return
				}
				n, e := io.Copy(hash, r.Body)
				if e != nil {
					t.Error(e)
				}
				before := confirmed
				confirmed += n
				sent.Add(n)
				if before < cut && confirmed >= cut {
					w.WriteHeader(503)
					return
				}
			}
			if confirmed == size {
				if fmt.Sprintf("%x", hash.Sum(nil)) != want {
					t.Error("upload hash mismatch")
				}
				fmt.Fprint(w, rec)
				return
			}
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", confirmed-1))
			w.WriteHeader(308)
		default:
			w.WriteHeader(404)
		}
	})
	c.client = http.DefaultClient
	c.identity = "fixture"
	start := time.Now()
	up, e := c.upload(src, core.Remote{Account: "test", Parts: []string{"model.safetensors"}})
	if e != nil || up.SHA256 != want || sent.Load() != size || probes.Load() != 1 {
		t.Fatal(e, sent.Load(), probes.Load())
	}
	t.Logf("upload bytes=%d probes=%d seconds=%.3f", sent.Load(), probes.Load(), time.Since(start).Seconds())
	dst := filepath.Join(dir, "back.safetensors")
	start = time.Now()
	out, e := c.download(core.Remote{Account: "test", ID: "obj"}, dst)
	if e != nil || gets.Load() != 2 || out.SHA256 != want {
		t.Fatal(e, gets.Load())
	}
	t.Logf("download offset=%d suffix=%d seconds=%.3f", int64(cut), size-cut, time.Since(start).Seconds())
	actual, e := core.Digest(dst)
	if e != nil || actual != want {
		t.Fatal("disk verification failed")
	}
	t.Log("sha256", actual)
}
