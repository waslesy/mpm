//go:build !no_google

package google

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/testutil"
	"golang.org/x/oauth2"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func fake(t *testing.T, h http.HandlerFunc) cloud {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	s, e := drive.NewService(t.Context(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/drive/v3/"))
	if e != nil {
		t.Fatal(e)
	}
	return cloud{ctx: t.Context(), s: s}
}
func TestAliases(t *testing.T) {
	v := core.Vault(t.TempDir())
	a, e := core.Alias("MaIn")
	if e != nil || a != "main" {
		t.Fatal(a, e)
	}
	for _, bad := range []string{"C", "Key", "..", "a/b", "foo."} {
		if _, e = core.Alias(bad); e == nil {
			t.Fatal(bad)
		}
	}
	x := core.Account{Client: "test1", Refresh: "mock-only", Identity: "u1"}
	if e = v.Save(a, x); e != nil {
		t.Fatal(e)
	}
	if e = v.Save("main", core.Account{}); e == nil {
		t.Fatal("replaced account")
	}
	if b, err := os.ReadFile(v.Path(a)); err != nil || bytes.Contains(b, []byte(x.Refresh)) {
		t.Fatal("missing or plaintext credential", err)
	}
	if y, e := v.Load(a); e != nil || y != x {
		t.Fatal("load failed", e)
	}
	if e = v.Save("other", core.Account{Client: "test2", Refresh: "mock2", Identity: "u2"}); e != nil {
		t.Fatal(e)
	}
	names, e := v.Names()
	if e != nil || strings.Join(names, ",") != "main,other" {
		t.Fatal(names, e)
	}
	r, ok, e := core.ParseRemote("MAIN:/My Data/Model.PT")
	if !ok || e != nil || r.Account != "main" || r.Parts[1] != "Model.PT" {
		t.Fatal(r, e)
	}
	if _, ok, _ := core.ParseRemote("C:/work/A"); ok {
		t.Fatal("Drive letter")
	}
	if _, _, e := core.ParseRemote("main:/../x"); e == nil {
		t.Fatal("traversal")
	}
}
func TestQuota(t *testing.T) {
	get := func(ctx context.Context, a string) (*drive.Service, error) {
		return fake(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/drive/v3/about" {
				t.Error("wrong route")
			}
			if a == "other" {
				fmt.Fprint(w, `{"user":{"permissionId":"2"},"storageQuota":{"usage":"7"}}`)
				return
			}
			fmt.Fprint(w, `{"user":{"permissionId":"1"},"storageQuota":{"limit":"100","usage":"22","usageInDrive":"13","usageInDriveTrash":"2"}}`)
		}).s, nil
	}
	rows, e := storage(t.Context(), []string{"main", "backup", "other"}, get)
	if e != nil || len(rows) != 2 || len(rows[0].Aliases) != 2 || *rows[0].FreeBytes != 78 || rows[1].FreeBytes != nil {
		t.Fatal(rows, e)
	}
}
func TestPagination(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path == "/drive/v3/files/Bb" {
			fmt.Fprint(w, `{"id":"Bb","name":"Case"}`)
			return
		}
		if !strings.Contains(q.Get("q"), "trashed = false") {
			t.Error("missing filter")
		}
		if q.Get("pageToken") == "next" {
			fmt.Fprint(w, `{"files":[{"id":"Bb","name":"Case"}]}`)
			return
		}
		fmt.Fprint(w, `{"nextPageToken":"next","files":[{"id":"Aa","name":"Case"}]}`)
	})
	p, e := c.page("root", "", "", 1)
	if e != nil || p.NextPageToken != "next" {
		t.Fatal(p, e)
	}
	if _, e = c.find("root", "Case"); e == nil || !strings.Contains(e.Error(), "Bb") {
		t.Fatal(e)
	}
	r, _, _ := core.ParseRemote("MAIN:id:Bb")
	f, e := c.resolve(r)
	if e != nil || f.Id != "Bb" {
		t.Fatal(f, e)
	}
}
func TestDownload(t *testing.T) {
	data := "weights"
	good := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	for _, body := range []string{data, "corrupt", "short"} {
		c := fake(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("alt") == "media" {
				fmt.Fprint(w, body)
				return
			}
			fmt.Fprintf(w, `{"id":"Ab","name":"Weight.bin","size":"7","sha256Checksum":"%s"}`, good)
		})
		dir := t.TempDir()
		r := core.Remote{Account: "main", ID: "Ab"}
		got, e := c.download(r, dir)
		files, _ := os.ReadDir(dir)
		if body != data {
			if e == nil || len(files) > 0 {
				t.Fatal("bad download published")
			}
			continue
		}
		if e != nil || len(files) != 1 || got.SHA256 != good {
			t.Fatal(got, e)
		}
		if _, e = c.download(r, dir); e == nil {
			t.Fatal("overwrote destination")
		}
	}
}
func TestChunkUpload(t *testing.T) {
	data := bytes.Repeat([]byte("X"), (8<<20)+13)
	h := fmt.Sprintf("%x", sha256.Sum256(data))
	src := filepath.Join(t.TempDir(), "Case.bin")
	if e := os.WriteFile(src, data, 0600); e != nil {
		t.Fatal(e)
	}
	var count atomic.Int32
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v3/files":
			fmt.Fprint(w, `{"files":[]}`)
		case "/upload/drive/v3/files":
			if r.URL.Query().Get("uploadType") != "resumable" {
				t.Error("not resumable")
			}
			var meta drive.File
			if json.NewDecoder(r.Body).Decode(&meta) != nil || meta.Name != "Case.bin" || meta.Parents[0] != "root" {
				t.Error("metadata")
			}
			w.Header().Set("Location", "http://"+r.Host+"/chunk")
		case "/chunk":
			b, e := io.ReadAll(r.Body)
			if e != nil {
				t.Error(e)
			}
			attempt := count.Add(1)
			if attempt == 1 {
				if !bytes.Equal(b, data[:8<<20]) {
					t.Error("chunk one")
				}
				w.Header().Set("Range", "bytes=0-8388607")
				w.Header().Set("X-HTTP-Status-Code-Override", "308")
				w.WriteHeader(200)
				return
			}
			if !bytes.Equal(b, data[8<<20:]) {
				t.Error("chunk two")
			}
			if attempt == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprintf(w, `{"id":"Ab","name":"Case.bin","size":"%d","sha256Checksum":"%s"}`, len(data), h)
		default:
			t.Error("unexpected route")
			w.WriteHeader(400)
		}
	})
	r, _, _ := core.ParseRemote("Main:/")
	got, e := c.upload(src, r)
	if e != nil || got.SHA256 != h || count.Load() != 3 {
		t.Fatal(got, e, count.Load())
	}
}
func TestConsentAndRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var refreshed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.FormValue("grant_type") {
		case "authorization_code":
			if r.FormValue("code_verifier") == "" || r.FormValue("code") != "mock" {
				t.Error("missing verifier or code")
			}
			fmt.Fprint(w, `{"access_token":"mock","token_type":"Bearer","refresh_token":"offline","expires_in":3600}`)
		case "refresh_token":
			if r.FormValue("refresh_token") != "offline" {
				t.Error("wrong account")
			}
			refreshed.Store(true)
			fmt.Fprint(w, `{"access_token":"fresh","token_type":"Bearer","expires_in":3600}`)
		default:
			t.Error("unexpected grant")
		}
	}))
	defer srv.Close()
	cfg := config(core.Account{Client: "test", Secret: "fake", ReadOnly: true})
	cfg.Endpoint = oauth2.Endpoint{AuthURL: srv.URL, TokenURL: srv.URL}
	tok, e := authorize(ctx, cfg, func(raw string) error {
		u, e := url.Parse(raw)
		if e != nil {
			return e
		}
		q := u.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("scope") != drive.DriveReadonlyScope || q.Get("access_type") != "offline" {
			t.Error("OAuth parameters")
		}
		for _, state := range []string{"wrong", q.Get("state")} {
			res, e := http.Get(q.Get("redirect_uri") + "?code=mock&state=" + url.QueryEscape(state))
			if e != nil {
				return e
			}
			res.Body.Close()
			if state == "wrong" && res.StatusCode != 400 {
				t.Error("bad state accepted")
			}
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	_, e = cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: tok.RefreshToken}).Token()
	if e != nil || !refreshed.Load() {
		t.Fatal("refresh failed")
	}
}
func TestUploadConflict(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Case.bin")
	testutil.Write(t, src, "123")
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("attempted overwrite")
		}
		fmt.Fprint(w, `{"files":[{"name":"Case.bin","id":"A"}]}`)
	})
	if _, e := c.upload(src, core.Remote{Account: "main", Dir: true}); e == nil || !strings.Contains(e.Error(), "exists") {
		t.Fatal(e)
	}
}
func TestSmallRoundTrip(t *testing.T) {
	data := []byte("Kiln\x00 small file\n")
	src := filepath.Join(t.TempDir(), "Small.bin")
	testutil.Write(t, src, string(data))
	dst := filepath.Join(t.TempDir(), "back.bin")
	var stored atomic.Value
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v3/files":
			fmt.Fprint(w, `{"files":[]}`)
			return
		case "/upload/drive/v3/files":
			if r.URL.Query().Get("uploadType") != "multipart" {
				t.Error("expected multipart")
				w.WriteHeader(400)
				return
			}
			_, params, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
			mr := multipart.NewReader(r.Body, params["boundary"])
			if e != nil {
				t.Error(e)
				w.WriteHeader(400)
				return
			}
			if _, e = mr.NextPart(); e != nil {
				t.Error(e)
				return
			}
			part, e := mr.NextPart()
			if e != nil {
				t.Error(e)
				return
			}
			b, e := io.ReadAll(part)
			if e != nil {
				t.Error(e)
				return
			}
			stored.Store(b)
		case "/drive/v3/files/Blob":
			if r.URL.Query().Get("alt") == "media" {
				w.Write(stored.Load().([]byte))
				return
			}
		default:
			t.Error("unexpected route")
			w.WriteHeader(400)
			return
		}
		b := stored.Load().([]byte)
		fmt.Fprintf(w, `{"id":"Blob","name":"Small.bin","size":"%d","sha256Checksum":"%x"}`, len(b), sha256.Sum256(b))
	})
	up, e := c.upload(src, core.Remote{Account: "main", Dir: true})
	if e != nil {
		t.Fatal(e)
	}
	down, e := c.download(core.Remote{Account: "main", ID: up.ID}, dst)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(dst)
	if e != nil || !bytes.Equal(data, b) || down != up {
		t.Fatal("round trip mismatch")
	}
}

func TestMkdir(t *testing.T) {
	var created atomic.Bool
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if created.Load() {
				fmt.Fprint(w, `{"files":[{"id":"Ab","name":"New"}]}`)
			} else {
				fmt.Fprint(w, `{}`)
			}
			return
		}
		var m drive.File
		if json.NewDecoder(r.Body).Decode(&m) != nil || m.Name != "New" || m.MimeType != folder || len(m.Parents) != 1 || m.Parents[0] != "root" || created.Swap(true) {
			t.Error("bad creation")
		}
		fmt.Fprint(w, `{"id":"Ab"}`)
	})
	r, _, _ := core.ParseRemote("MaIn:/New/")
	if f, e := c.mkdir(r); e != nil || f.Id != "Ab" {
		t.Fatal(e)
	}
	for _, v := range []core.Remote{r, {Dir: true}, {ID: "Ab"}} {
		if _, e := c.mkdir(v); e == nil {
			t.Fatal("invalid or duplicate")
		}
	}
}

type flaky struct{ calls int }

func (f *flaky) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls++
	if f.calls == 1 {
		return nil, io.EOF
	}
	return &http.Response{StatusCode: 200}, nil
}
func TestReadRetryOnly(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		f := &flaky{}
		r := httptest.NewRequest(method, "/", nil)
		r.Body = nil
		_, e := (driveTransport{f}).RoundTrip(r)
		if method == "GET" && (e != nil || f.calls != 2) || method == "POST" && (e == nil || f.calls != 1) {
			t.Fatal(method, e, f.calls)
		}
	}
}
func TestSafeRefreshError(t *testing.T) {
	e := apiErr(&url.Error{URL: "hidden", Err: &oauth2.RetrieveError{ErrorCode: "invalid_grant", Body: []byte("hidden")}})
	if strings.Contains(e.Error(), "hidden") || !strings.Contains(e.Error(), "reauthorize") {
		t.Fatal("refresh diagnostic")
	}
}

func TestWindowsTimeout(t *testing.T) {
	if runtime.GOOS == "windows" && !winsockTransient(&url.Error{Err: syscall.Errno(10060)}) {
		t.Fatal("WSAETIMEDOUT")
	}
}

func TestInterruptedDownload(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") == "media" {
			w.Header().Set("Content-Length", "10")
			fmt.Fprint(w, "cut")
			return
		}
		fmt.Fprint(w, `{"id":"Ab","size":"10","name":"test.bin","sha256Checksum":"not-reached"}`)
	})
	dir := t.TempDir()
	_, e := c.download(core.Remote{ID: "Ab"}, dir)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 || e == nil || !strings.Contains(e.Error(), "EOF") {
		t.Fatal(e, err, len(files))
	}
}
func TestReadOnlyDriveWrites(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("APPDATA", cfg)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	dir, e := os.UserConfigDir()
	if e != nil || !strings.HasPrefix(dir, cfg) {
		t.Skip("no isolated config")
	}
	v := core.Vault(filepath.Join(dir, core.ConfigNamespace, "drive"))
	if e = v.Save("readonly", core.Account{Client: "mock", Identity: "mock", Refresh: "mock", ReadOnly: true}); e != nil {
		t.Fatal(e)
	}
	for _, a := range [][]string{{"mkdir", "Readonly:/new"}, {"cp", "source", "READONLY:/"}} {
		if _, e = core.DriveCLI(a); e == nil || e.Error() != "account is read-only" {
			t.Fatal(e)
		}
	}
}

func TestPageCycle(t *testing.T) {
	var calls atomic.Int32
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 3 {
			w.WriteHeader(400)
			return
		}
		token := "a"
		if r.URL.Query().Get("pageToken") == "a" {
			token = "b"
		}
		fmt.Fprintf(w, `{"nextPageToken":%q}`, token)
	})
	if _, e := c.find("root", "x"); e == nil || !strings.Contains(e.Error(), "repeated") || calls.Load() != 3 {
		t.Fatal(e, calls.Load())
	}
}
func TestLiteralJSONName(t *testing.T) {
	args := core.CLIArgs([]string{"mpm", "--json", "cp", "--", "--json", "MAIN:/A"})
	if strings.Join(args, " ") != "mpm cp --json MAIN:/A" {
		t.Fatal(args)
	}
	v, e := core.Dispatch([]string{"--help"})
	if e != nil || (v.(map[string]string)["stoke"] != "") != (core.ConfigNamespace == "Kiln") {
		t.Fatal(e)
	}
}

func TestResumeRange(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("APPDATA", cfg)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	data := bytes.Repeat([]byte("x"), 8<<20)
	h := fmt.Sprintf("%x", sha256.Sum256(data))
	var calls atomic.Int32
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") != "media" {
			fmt.Fprintf(w, `{"id":"X","size":"%d","sha256Checksum":"%s"}`, len(data), h)
			return
		}
		i := calls.Add(1)
		if i == 1 {
			w.Write(data[:1024])
			return
		}
		if r.Header.Get("Range") != "bytes=1024-" {
			t.Error("lost offset")
		}
		switch i {
		case 2:
			w.WriteHeader(200)
		case 3:
			w.Header().Set("Content-Range", "bytes 1-3/4")
			w.WriteHeader(206)
		default:
			w.Header().Set("Content-Range", "bytes 1024-8388607/8388608")
			w.WriteHeader(206)
			w.Write(data[1024:])
		}
	})
	r := core.Remote{Account: "main", ID: "X"}
	dst := filepath.Join(t.TempDir(), "out")
	for range 2 {
		if _, e := c.download(r, dst); e == nil {
			t.Fatal("accepted bad range")
		}
		if _, e := os.Stat(dst); !os.IsNotExist(e) {
			t.Fatal("published early")
		}
	}
	rec, e := c.download(r, dst)
	if e != nil || rec.SHA256 != h {
		t.Fatal(e)
	}
	files, _ := os.ReadDir(filepath.Dir(dst))
	if len(files) != 1 {
		t.Fatal("partial left behind")
	}
}
func TestResumeIdentity(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("APPDATA", cfg)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	dst := filepath.Join(t.TempDir(), "x")
	meta := core.DownloadFile{ID: "A", Size: 8 << 20, SHA256: "fixture", Revision: "R"}
	a, done, e := core.OpenPartial(dst, "account1", meta)
	if e != nil {
		t.Fatal(e)
	}
	defer done(true)
	defer a.Close()
	if _, _, e = core.OpenPartial(dst, "account1", meta); e == nil {
		t.Fatal("concurrent writer")
	}
	for _, id := range []string{"account2", "account1"} {
		if id == "account1" {
			meta.Revision = "R2"
		}
		b, finish, e := core.OpenPartial(dst, id, meta)
		if e != nil || b.Name() == a.Name() {
			t.Fatal("identity collision", e)
		}
		b.Close()
		finish(true)
	}
}

func TestCrossProcessDownload(t *testing.T) {
	if endpoint := os.Getenv("KILN_TEST_RESUME_SERVER"); endpoint != "" {
		s, e := drive.NewService(t.Context(), option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(endpoint+"/drive/v3/"))
		if e != nil {
			t.Fatal(e)
		}
		_, e = (cloud{ctx: t.Context(), s: s}).downloadAs(core.Remote{Account: "main", ID: "file"}, os.Getenv("KILN_TEST_RESUME_DST"), "user", "")
		if e != nil {
			t.Fatal(e)
		}
		return
	}
	cfg := t.TempDir()
	dst := filepath.Join(cfg, "result.bin")
	data := bytes.Repeat([]byte("abcd"), 2<<20)
	want := sha256.Sum256(data)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") != "media" {
			fmt.Fprintf(w, `{"id":"file","size":"%d","sha256Checksum":"%x"}`, len(data), want)
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:1<<20])
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(12 * time.Second):
			}
			return
		}
		if r.Header.Get("Range") != "bytes=1048576-" {
			t.Error("wrong range")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Range", "bytes 1048576-8388607/8388608")
		w.WriteHeader(206)
		w.Write(data[1<<20:])
	}))
	defer srv.Close()
	t.Setenv("APPDATA", cfg)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	t.Setenv("KILN_TEST_RESUME_SERVER", srv.URL)
	t.Setenv("KILN_TEST_RESUME_DST", dst)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrossProcessDownload$")
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(8 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		names, _ := filepath.Glob(filepath.Join(cfg, ".kiln-part-*"))
		if len(names) == 1 {
			if info, e := os.Stat(names[0]); e == nil && info.Size() == 1<<20 {
				ready = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if !ready {
		t.Fatal("partial not written")
	}
	if _, e := os.Stat(dst); !os.IsNotExist(e) {
		t.Fatal("published incomplete file")
	}
	if out, e := exec.Command(os.Args[0], "-test.run=^TestCrossProcessDownload$").CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	got, e := os.ReadFile(dst)
	if e != nil || sha256.Sum256(got) != want || calls.Load() != 2 {
		t.Fatal("resume mismatch", e)
	}
}
func TestExpectedHashBeforeDownload(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") == "media" {
			t.Error("unexpected transfer")
		}
		fmt.Fprint(w, `{"id":"F","size":"2","sha256Checksum":"wrong"}`)
	})
	if _, e := c.downloadAs(core.Remote{ID: "F"}, t.TempDir(), "user", strings.Repeat("a", 64)); e == nil || !strings.Contains(e.Error(), "expected digest") {
		t.Fatal(e)
	}
	for _, args := range [][]string{{"cp", "MAIN:/x", "x", "--sha256", "xx"}, {"cp", "x", "MAIN:/x", "--sha256", strings.Repeat("a", 64)}} {
		if _, e := core.DriveCLI(args); e == nil || strings.Contains(e.Error(), "unknown account") {
			t.Fatal(e)
		}
	}
}
func TestIdleVPN(t *testing.T) {
	for _, headers := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if headers {
				w.Write([]byte("start"))
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()
		get := func(ctx context.Context, off int64) (*http.Response, error) {
			req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
			return srv.Client().Do(req)
		}
		n, e := core.ReadMedia(t.Context(), get, io.Discard, make([]byte, 128), 0, 100, 250*time.Millisecond)
		if !errors.Is(e, core.ErrMediaInterrupted) || headers && n != 5 {
			t.Fatal(n, e)
		}
	}
}
func TestLocalGoogleProxy(t *testing.T) {
	for _, v := range []string{"127.0.0.1:8080", "http=localhost:8081;https=127.0.0.1:8080", "http://[::1]:8080"} {
		u := localProxy(v)
		if u == nil || u.Port() != "8080" {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"", "http=localhost:8080", "localhost:0", "127.0.0.1.example:80", "http://user@localhost:80", "localhost:70000", "10.0.0.1:80"} {
		if localProxy(v) != nil {
			t.Fatal(v)
		}
	}
	t.Setenv("HTTPS_PROXY", "http://localhost:8899")
	if googleNetwork(t.Context()).Value(oauth2.HTTPClient) != nil {
		t.Fatal("overrode environment")
	}
}
