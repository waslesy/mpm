//go:build !no_google

package google

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/testutil"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestDriveUploadRestart(t *testing.T) {
	if ep := os.Getenv("KILN_TEST_UPLOAD_EP"); ep != "" {
		s, e := drive.NewService(t.Context(), option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(ep+"/drive/v3/"))
		if e != nil {
			t.Fatal(e)
		}
		c := cloud{ctx: t.Context(), s: s, client: http.DefaultClient, identity: "user"}
		if _, e = c.upload(os.Getenv("KILN_TEST_UPLOAD_SRC"), core.Remote{Dir: true, Account: "main"}); e != nil {
			t.Fatal(e)
		}
		return
	}
	dir := testutil.IsolateTransfers(t)
	data := append(bytes.Repeat([]byte("a"), driveChunk), []byte("tail")...)
	src := filepath.Join(dir, "M.bin")
	testutil.Write(t, src, string(data))
	var starts, first, query, last atomic.Int32
	ready := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v3/files":
			fmt.Fprint(w, `{"files":[]}`)
		case "/drive/v3/files/generateIds":
			fmt.Fprint(w, `{"ids":["Reserved"]}`)
		case "/drive/v3/files/Reserved":
			w.WriteHeader(404)
		case "/upload/drive/v3/files":
			if r.Method == "POST" {
				starts.Add(1)
				w.Header().Set("Location", "http://"+r.Host+r.URL.Path+"?upload_id=sample")
				return
			}
			v, _ := io.ReadAll(r.Body)
			switch r.Header.Get("Content-Range") {
			case "bytes 0-8388607/8388612":
				first.Add(1)
				if !bytes.Equal(v, data[:driveChunk]) {
					t.Error("bad first part")
				}
				ready <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
				return
			case "bytes */8388612":
				query.Add(1)
				w.Header().Set("Range", "bytes=0-8388607")
				w.WriteHeader(308)
			case "bytes 8388608-8388611/8388612":
				last.Add(1)
				if string(v) != "tail" {
					t.Error("wrong suffix")
				}
				fmt.Fprintf(w, `{"id":"Reserved","name":"M.bin","size":"8388612","sha256Checksum":"%x"}`, sha256.Sum256(data))
			default:
				t.Error("wrong content range")
				w.WriteHeader(400)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	t.Setenv("KILN_TEST_UPLOAD_EP", srv.URL)
	t.Setenv("KILN_TEST_UPLOAD_SRC", src)
	t.Setenv("KILN_DRIVE_CHUNK_MIB", "8")
	cmd := exec.Command(os.Args[0], "-test.run=^TestDriveUploadRestart$")
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-ready:
	case <-time.After(8 * time.Second):
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal(log.String())
	}
	cmd.Process.Kill()
	cmd.Wait()
	t.Setenv("KILN_DRIVE_CHUNK_MIB", "32")
	if out, e := exec.Command(os.Args[0], "-test.run=^TestDriveUploadRestart$").CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	if starts.Load() != 1 || first.Load() != 1 || last.Load() != 1 || query.Load() != 1 {
		t.Fatal("duplicate upload")
	}
}
func TestDriveLostReceipt(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	src := filepath.Join(dir, "m.bin")
	data := bytes.Repeat([]byte("x"), driveChunk)
	testutil.Write(t, src, string(data))
	h := fmt.Sprintf("%x", sha256.Sum256(data))
	p, l, e := core.UploadLock("drive", "user", "root", "m.bin")
	if e != nil {
		t.Fatal(e)
	}
	l.Close()
	if e = (core.UploadState{ID: "Reserved", SHA: h}).Save(p); e != nil {
		t.Fatal(e)
	}
	if _, e = core.ReadUpload(p, "changed"); e == nil {
		t.Fatal("source changed")
	}
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("recreated file")
		}
		fmt.Fprintf(w, `{"files":[{"name":"m.bin","id":"Reserved","size":"8388608","sha256Checksum":"%s"}]}`, h)
	})
	c.identity = "user"
	c.client = http.DefaultClient
	if _, e = c.upload(src, core.Remote{Dir: true}); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(p); !os.IsNotExist(e) {
		t.Fatal("stale state")
	}
	if validSession("https://www.googleapis.com/", "https://malicious.invalid/upload/drive/v3/files?upload_id=x") {
		t.Fatal("host")
	}
}
func TestDriveOffsets(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		next int64
		bad  bool
	}{{"", 0, false}, {"bytes=0-2", 3, false}, {"bytes=1-2", 0, true}, {"bytes=0-7", 0, true}, {"bytes=0-99", 0, true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Range") != "bytes */8" {
				t.Error("probe")
			}
			w.Header().Set("Range", tc.raw)
			w.WriteHeader(308)
		}))
		n, _, _, e := drivePut(t.Context(), srv.Client(), srv.URL, bytes.NewReader(nil), 0, 8, driveChunk, true)
		srv.Close()
		if (e != nil) != tc.bad || n != tc.next {
			t.Fatal(tc, n, e)
		}
	}
}
func TestDriveChunkSelection(t *testing.T) {
	for key, want := range map[string]int64{"": 8, "8": 8, "16": 16, "32": 32, "999": 0} {
		t.Setenv("KILN_DRIVE_CHUNK_MIB", key)
		got, e := drivePartSize()
		if got != want<<20 || (e != nil) != (want == 0) {
			t.Fatal(key, e)
		}
	}
}
