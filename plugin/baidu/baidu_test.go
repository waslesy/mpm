//go:build !no_baidu

package baidu

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/testutil"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type panMock func(*http.Request) (*http.Response, error)

func (m panMock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func mockPan(t *testing.T, h http.HandlerFunc) pan {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = panMock(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		h(w, r)
		return w.Result(), nil
	})
	return pan{t.Context(), core.Account{Provider: "baidu", Client: "demo", AppName: "Kiln", Identity: "42", Refresh: "old", Access: "private"}}
}
func TestPanUploadAndDownload(t *testing.T) {
	testutil.IsolateTransfers(t)
	data := append(bytes.Repeat([]byte("x"), panChunk), []byte("tail")...)
	dir := t.TempDir()
	src := filepath.Join(dir, "A.bin")
	testutil.Write(t, src, string(data))
	dst := filepath.Join(dir, "recovered")
	const meta = `{"path":"/apps/Kiln/A.bin","fs_id":18014398509481987,"size":4194308,"dlink":"https://d.pcs.baidu.com/blob"}`
	calls := 0
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("method") {
		case "precreate", "create":
			if r.FormValue("rtype") != "0" || r.FormValue("path") != "/apps/Kiln/A.bin" {
				t.Fatal("overwrite or path")
			}
			if q.Get("method") == "precreate" {
				fmt.Fprint(w, `{"uploadid":"pending","block_list":[1]}`)
			} else {
				if calls != 1 || r.FormValue("uploadid") != "pending" {
					t.Fatal("missing part")
				}
				fmt.Fprint(w, meta)
			}
		case "locateupload":
			fmt.Fprint(w, `{"servers":[{"server":"https://up.pcs.baidu.com"}]}`)
		case "upload":
			calls++
			f, _, e := r.FormFile("file")
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			v, _ := io.ReadAll(f)
			if string(v) != "tail" || q.Get("partseq") != "1" {
				t.Fatal("wrong block")
			}
			fmt.Fprintf(w, `{"md5":"%x"}`, md5.Sum(v))
		case "filemetas":
			fmt.Fprint(w, `{"list":[`+meta+`]}`)
		case "meta":
			fmt.Fprint(w, `{"info":[`+meta+`]}`)
		case "":
			if r.URL.Path != "/blob" || r.UserAgent() != "pan.baidu.com" {
				t.Fatal("bad media request")
			}
			w.Write(data)
		default:
			t.Fatal("unexpected request")
		}
	})
	r, _, _ := core.ParseRemote("BD:/")
	up, e := b.upload(r, src)
	if e != nil {
		t.Fatal(e)
	}
	r, _, _ = core.ParseRemote("bd:id:18014398509481987")
	if _, e = b.download(r, dst, strings.Repeat("0", 64)); e == nil {
		t.Fatal("corrupt download published")
	}
	if _, e = os.Stat(dst); !os.IsNotExist(e) {
		t.Fatal("published before verify")
	}
	down, e := b.download(r, dst, fmt.Sprintf("%x", sha256.Sum256(data)))
	if e != nil {
		t.Fatal(e)
	}
	a, _ := json.Marshal(up)
	z, _ := json.Marshal(down)
	if !bytes.Equal(a, z) || !strings.Contains(string(a), fmt.Sprintf("%x", sha256.Sum256(data))) {
		t.Fatal("receipt mismatch")
	}
	if _, e = b.download(r, dst, ""); e == nil {
		t.Fatal("overwrite")
	}
	r, _, _ = core.ParseRemote("bd:/A.bin")
	f, _, e := b.stat(r, false)
	if e != nil || f.ID.String() != "18014398509481987" {
		t.Fatal(e)
	}
}
func TestPanPaginationAndBoundary(t *testing.T) {
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("method") {
		case "list":
			if q.Get("start") != "1" || q.Get("dir") != "/apps/Kiln/中文 A" {
				t.Fatal("offset")
			}
			fmt.Fprint(w, `{"list":[{"fs_id":42,"path":"/apps/Kiln/中文 A/f"}]}`)
		case "filemetas":
			fmt.Fprint(w, `{"list":[{"fs_id":42,"path":"/apps/Kiln2/f"}]}`)
		case "create":
			fmt.Fprint(w, `{"errno":-8,"errmsg":"private"}`)
		}
	})
	r, _, _ := core.ParseRemote("BD:/中文 A")
	v, e := b.command([]string{"ls"}, r, 1, "1")
	if e != nil || v.(map[string]any)["nextPageToken"] != "2" {
		t.Fatal(e)
	}
	if _, e = b.command([]string{"mkdir"}, r, 0, ""); e == nil || strings.Contains(e.Error(), "private") {
		t.Fatal("conflict")
	}
	if _, _, e = b.stat(core.Remote{ID: "42"}, false); e == nil {
		t.Fatal("out of root")
	}
	if baiduURL("https://pan.baidu.com.other.example/") {
		t.Fatal("host")
	}
}
func TestPanRefreshAndIsolation(t *testing.T) {
	calls := 0
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"access_token":"new","refresh_token":"rotated","expires_in":3600}`)
	})
	v := core.Vault(t.TempDir())
	if e := v.Save("bd", b.x); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		p, e := openPan(v, b.ctx, "bd", b.x)
		if e != nil || p.x.Refresh != "rotated" || p.x.Expires < time.Now().Unix() {
			t.Fatal(e)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	f, e := core.LockFile(v.Path("bd") + ".lock")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if _, e = openPan(v, b.ctx, "bd", b.x); e == nil {
		t.Fatal("double refresh")
	}
}
func TestPanBadChunk(t *testing.T) {
	testutil.IsolateTransfers(t)
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("method") {
		case "precreate":
			fmt.Fprint(w, `{"uploadid":"x","block_list":[0]}`)
		case "locateupload":
			fmt.Fprint(w, `{"servers":[{"server":"https://up.pcs.baidu.com"}]}`)
		case "upload":
			fmt.Fprint(w, `{"md5":"bad"}`)
		default:
			t.Fatal("merged invalid part")
		}
	})
	p := filepath.Join(t.TempDir(), "f")
	if e := os.WriteFile(p, []byte("a"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := b.upload(core.Remote{Dir: true}, p); e == nil || !strings.Contains(e.Error(), "checksum") {
		t.Fatal(e)
	}
}
func TestBaiduQRLoginAndQuota(t *testing.T) {
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/2.0/device/code":
			fmt.Fprint(w, `{"device_code":"fixture","qrcode_url":"https://openapi.baidu.com/fixture","expires_in":60,"interval":5}`)
		case "/oauth/2.0/token":
			if r.URL.Query().Get("grant_type") != "device_token" {
				t.Fatal("grant")
			}
			fmt.Fprint(w, `{"access_token":"mock","refresh_token":"offline","expires_in":3600}`)
		case "/rest/2.0/xpan/nas":
			fmt.Fprint(w, `{"uk":10002}`)
		case "/api/quota":
			fmt.Fprint(w, `{"total":123,"used":23}`)
		default:
			t.Fatal("unexpected endpoint")
		}
	})
	cfg := filepath.Join(t.TempDir(), "app.json")
	testutil.Write(t, cfg, `{"AppName":"Kiln","AppKey":"demo","SecretKey":"demo"}`)
	v := core.Vault(t.TempDir())
	if _, e := loginBaidu(v, b.ctx, "bd", cfg, true, func(string) error { return nil }); e != nil {
		t.Fatal(e)
	}
	x, e := v.Load("bd")
	if e != nil || !x.ReadOnly || x.Provider != "baidu" {
		t.Fatal(e)
	}
	if _, e = v.FileCommand(b.ctx, []string{"mkdir", "BD:/test"}); e == nil || !strings.Contains(e.Error(), "read-only") {
		t.Fatal(e)
	}
	rows, e := v.Quotas(b.ctx, []string{"bd"})
	if e != nil || len(rows) != 1 || *rows[0].FreeBytes != 100 {
		t.Fatal(e)
	}
}
func TestPanRangeReconnect(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	data := bytes.Repeat([]byte("b"), 8<<20)
	calls := 0
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("method") == "meta" {
			fmt.Fprint(w, `{"list":[{"path":"/apps/Kiln/M.bin","size":8388608,"md5":"cloud-version","server_mtime":10,"fs_id":42,"dlink":"https://d.pcs.baidu.com/blob"}]}`)
			return
		}
		calls++
		if calls == 1 {
			names, _ := filepath.Glob(filepath.Join(dir, "*.downloading"))
			if len(names) != 1 {
				t.Fatal("suffix")
			}
			w.Write(data[:1024])
			return
		}
		if r.Header.Get("Range") != "bytes=1024-" {
			t.Fatal("range")
		}
		w.Header().Set("Content-Range", "bytes 1024-8388607/8388608")
		w.WriteHeader(206)
		w.Write(data[1024:])
	})
	r, _, _ := core.ParseRemote("bd:/M.bin")
	if _, e := b.download(r, dir, ""); e != nil || calls != 2 {
		t.Fatal(e, calls)
	}
}
func TestPanResumeParts(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	p := filepath.Join(dir, "sample.bin")
	data := append(bytes.Repeat([]byte("a"), panChunk), 1)
	testutil.Write(t, p, string(data))
	first, tail, pre := 0, 0, 0
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("method") {
		case "precreate":
			pre++
			fmt.Fprint(w, `{"uploadid":"pending","block_list":[0,1]}`)
		case "locateupload":
			fmt.Fprint(w, `{"servers":[{"server":"https://up.pcs.baidu.com"}]}`)
		case "upload":
			if q.Get("partseq") == "0" {
				first++
				fmt.Fprintf(w, `{"md5":"%x"}`, md5.Sum(data[:panChunk]))
				return
			}
			tail++
			if tail == 1 {
				fmt.Fprint(w, `{"errno":20012}`)
				return
			}
			fmt.Fprintf(w, `{"md5":"%x"}`, md5.Sum(data[panChunk:]))
		case "create":
			fmt.Fprint(w, `{"path":"/apps/Kiln/sample.bin","fs_id":123,"size":4194305}`)
		}
	})
	r := core.Remote{Dir: true, Account: "bd"}
	if _, e := b.upload(r, p); e == nil {
		t.Fatal("expected interruption")
	}
	if _, e := b.upload(r, p); e != nil || first != 1 || tail != 2 || pre != 1 {
		t.Fatal(e, pre, first, tail)
	}
}
func TestBaiduDirectoryGrant(t *testing.T) {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	callback := "http://" + ln.Addr().String() + "/callback"
	ln.Close()
	local := http.Client{Transport: &http.Transport{}}
	defer local.CloseIdleConnections()
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.RawQuery != "" {
			t.Fatal("wrong exchange")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid token request")
		}
		switch r.URL.Path {
		case "/xpan/oauth/code2token":
			if body["redirect_uri"] != callback || body["code"] != "mock" {
				t.Fatal("callback mismatch")
			}
			fmt.Fprint(w, `{"access_token":"new","refresh_token":"rotate","expires_in":3600,"authorized_paths":["/"],"scope":"basic,netdisk"}`)
		case "/xpan/oauth/refreshtoken":
			fmt.Fprint(w, `{"access_token":"new2","refresh_token":"rotate2","expires_in":3600,"authorized_paths":["/模型","/apps/Kiln"]}`)
		default:
			t.Fatal("unexpected API")
		}
	})
	e = directoryLogin(&b.x, b.ctx, callback, func(raw string) error {
		u, _ := url.Parse(raw)
		q := u.Query()
		if q.Get("show_dir") != "1" || q.Get("state") == "" {
			t.Fatal("directory option")
		}
		for _, state := range []string{"wrong", q.Get("state")} {
			resp, e := local.Get(callback + "?code=mock&state=" + state)
			if e != nil {
				return e
			}
			resp.Body.Close()
			if state == "wrong" && resp.StatusCode != 400 {
				t.Fatal("bad state accepted")
			}
		}
		return nil
	})
	if e != nil || !b.inside("/Models/old.bin") || b.root() != "/" {
		t.Fatal(e)
	}
	v := core.Vault(t.TempDir())
	b.x.Expires = 1
	if e = v.Save("bd", b.x); e != nil {
		t.Fatal(e)
	}
	b, e = openPan(v, b.ctx, "bd", b.x)
	if e != nil || b.inside("/模型2/x") || b.inside("/模型/../x") || !b.inside("/模型/M.bin") {
		t.Fatal(e)
	}
	if _, _, e = b.stat(core.Remote{Parts: []string{"private"}}, true); e == nil {
		t.Fatal("wrong scope")
	}
}
func TestPanLargeFiles(t *testing.T) {
	vip := 0
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("vip_version") != "v2" {
			t.Fatal("version")
		}
		fmt.Fprintf(w, `{"vip_type":%d}`, vip)
	})
	for _, tc := range []struct {
		tier        int
		size, chunk int64
	}{{0, 4 << 30, 4 << 20}, {0, 4<<30 + 1, 0}, {1, 5 << 30, 16 << 20}, {1, 10<<30 + 1, 0}, {2, 10 << 30, 32 << 20}, {2, 1 << 30, 32 << 20}, {1, 1 << 30, 16 << 20}, {2, 20 << 30, 32 << 20}, {2, 20<<30 + 1, 0}} {
		vip = tc.tier
		n, e := b.chunkSize(tc.size)
		if n != tc.chunk || (n == 0) != (e != nil) || n > 0 && (tc.size+n-1)/n > 1024 {
			t.Fatal(tc, n, e)
		}
	}
}
func TestPanPathMissingLink(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprint(moved), func(t *testing.T) {
			b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Query().Get("method") {
				case "meta":
					fmt.Fprint(w, `{"list":[{"path":"/apps/Kiln/m.bin","fs_id":123,"size":4}]}`)
				case "filemetas":
					if r.URL.Query().Get("fsids") != "[123]" {
						t.Fatal("wrong id")
					}
					name := "m"
					if moved {
						name = "other"
					}
					fmt.Fprintf(w, `{"list":[{"path":"/apps/Kiln/%s.bin","fs_id":123,"size":4,"dlink":"https://d.pcs.baidu.com/blob"}]}`, name)
				default:
					if moved {
						t.Fatal("downloaded moved item")
					}
					fmt.Fprint(w, "data")
				}
			})
			r, _, _ := core.ParseRemote("bd:/m.bin")
			_, e := b.download(r, t.TempDir(), fmt.Sprintf("%x", sha256.Sum256([]byte("data"))))
			if (e != nil) != moved {
				t.Fatal(e)
			}
		})
	}
}
func TestPanOutOfOrderResume(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	t.Setenv("KILN_PAN_SERIAL", "0")
	p := filepath.Join(dir, "x")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = f.Truncate(32 << 20); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, panChunk)
	h := fmt.Sprintf("%x", md5.Sum(buf))
	done := make(chan struct{})
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("method") == "locateupload" {
			fmt.Fprint(w, `{"servers":[{"server":"https://up.pcs.baidu.com"}]}`)
			return
		}
		if q.Get("partseq") == "1" {
			close(done)
			fmt.Fprintf(w, `{"md5":"%s"}`, h)
			return
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("workers stalled")
		}
		fmt.Fprint(w, `{"errno":20012}`)
	})
	state := core.UploadState{ID: "test", SHA: "m", Remaining: []int{0, 1}}
	key := filepath.Join(dir, "state")
	if e = b.sendParts(f, 32<<20, "/apps/Kiln/x", key, &state, []string{h, h}, panChunk, buf); e == nil {
		t.Fatal("missing failure")
	}
	saved, e := core.ReadUpload(key, "m")
	if e != nil || len(saved.Remaining) != 1 || saved.Remaining[0] != 0 {
		t.Fatal("lost confirmed part", e)
	}
}
func TestPanProgress(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	v := core.Vault(filepath.Join(dir, "vault"))
	x := core.Account{Provider: "baidu", AppName: "Kiln", Identity: "u", Refresh: "hidden", Client: "private"}
	if e := v.Save("bd", x); e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(dir, "q.bin")
	testutil.Write(t, src, "tail")
	if e := os.Truncate(src, 2*panChunk+7); e != nil {
		t.Fatal(e)
	}
	p, l, e := core.UploadLock("baidu", x.Identity, x.Client, "/apps/Kiln/q.bin")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	st := core.UploadState{ID: "sensitive", SHA: "hash", Size: 2*panChunk + 7, Remaining: []int{2, 0}}
	if e = st.Save(p); e != nil {
		t.Fatal(e)
	}
	result, e := v.UploadProgress(src, "BD:/")
	if e != nil {
		t.Fatal(e)
	}
	payload, _ := json.Marshal(result)
	if strings.Contains(string(payload), "sensitive") || result.(map[string]any)["pendingBytes"] != int64(panChunk+7) {
		t.Fatal("bad progress")
	}
	if e = os.Truncate(src, panChunk); e != nil {
		t.Fatal(e)
	}
	if _, e = v.UploadProgress(src, "bd:/q.bin"); e == nil {
		t.Fatal("wrong file size")
	}
}
func TestPanExpiredLink(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			dir := testutil.IsolateTransfers(t)
			data := bytes.Repeat([]byte("a"), 8<<20)
			requests := 0
			links := 0
			b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("method") == "filemetas" {
					links++
					version := "A"
					if links > 1 && changed {
						version = "B"
					}
					fmt.Fprintf(w, `{"list":[{"path":"/apps/Kiln/m","fs_id":7,"size":8388608,"md5":"%s","dlink":"https://d.pcs.baidu.com/file%d"}]}`, version, links)
					return
				}
				requests++
				switch requests {
				case 1:
					w.Write(data[:128])
				case 2:
					w.WriteHeader(http.StatusForbidden)
				case 3:
					if changed || r.URL.Path != "/file2" || r.Header.Get("Range") != "bytes=128-" {
						t.Fatal("invalid refresh")
					}
					w.Header().Set("Content-Range", "bytes 128-8388607/8388608")
					w.WriteHeader(206)
					w.Write(data[128:])
				default:
					t.Fatal("unexpected retry")
				}
			})
			dst := filepath.Join(dir, "m")
			_, e := b.download(core.Remote{Account: "bd", ID: "7"}, dst, fmt.Sprintf("%x", sha256.Sum256(data)))
			if (e != nil) != changed || links != 2 {
				t.Fatal(e, links)
			}
			if changed {
				if _, e = os.Stat(dst); !os.IsNotExist(e) {
					t.Fatal("mixed version published")
				}
			}
		})
	}
}
func TestPanMissingAtMerge(t *testing.T) {
	for _, fault := range []int{31363, -8, 31355} {
		t.Run(fmt.Sprint(fault), func(t *testing.T) {
			dir := testutil.IsolateTransfers(t)
			src := filepath.Join(dir, "m")
			testutil.Write(t, src, "abc")
			creates, pre := 0, 0
			b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Query().Get("method") {
				case "precreate":
					pre++
					if r.FormValue("uploadid") != "" || r.FormValue("rtype") != "0" {
						t.Fatal("stale or overwrite")
					}
					fmt.Fprintf(w, `{"uploadid":"id%d","block_list":[]}`, pre)
				case "create":
					creates++
					if creates == 1 {
						fmt.Fprintf(w, `{"errno":%d}`, fault)
						return
					}
					if r.FormValue("uploadid") != "id2" || fault != 31363 {
						t.Fatal("unsafe retry")
					}
					fmt.Fprint(w, `{"path":"/apps/Kiln/m","fs_id":101,"size":3}`)
				default:
					t.Fatal("unexpected")
				}
			})
			_, e := b.upload(core.Remote{Dir: true}, src)
			if fault == 31363 && (e != nil || pre != 2 || creates != 2) || fault != 31363 && (e == nil || pre != 1 || creates != 1) {
				t.Fatal(e, creates, pre)
			}
		})
	}
}

func TestPanEmptyCheckpoint(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	v := core.Vault(filepath.Join(dir, "vault"))
	x := core.Account{Provider: "baidu", AppName: "Kiln", Identity: "u", Refresh: "hidden", Client: "mock"}
	if e := v.Save("bd", x); e != nil {
		t.Fatal(e)
	}
	p, l, e := core.UploadLock("baidu", x.Identity, x.Client, "/apps/Kiln/q.bin")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	src := filepath.Join(dir, "q.bin")
	testutil.Write(t, src, "data")
	for _, s := range []core.UploadState{{SHA: "hash"}, {ID: "session", SHA: "hash", Remaining: []int{0, 0}}} {
		if e = s.Save(p); e != nil {
			t.Fatal(e)
		}
		if _, e = v.UploadProgress(src, "bd:/"); e == nil {
			t.Error("invalid progress reported")
		}
	}
}
func TestPanNullResponse(t *testing.T) {
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "null") })
	if _, e := b.command([]string{"ls"}, core.Remote{Account: "bd", Dir: true}, 100, ""); e == nil {
		t.Fatal("null is not an empty folder")
	}
}

func TestPanChangedBeforeRetry(t *testing.T) {
	dir := testutil.IsolateTransfers(t)
	p := filepath.Join(dir, "source")
	testutil.Write(t, p, "AAAA")
	calls := 0
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("method") {
		case "precreate":
			fmt.Fprint(w, `{"uploadid":"x","block_list":[0]}`)
		case "locateupload":
			fmt.Fprint(w, `{"servers":[{"server":"https://up.pcs.baidu.com"}]}`)
		case "upload":
			calls++
			testutil.Write(t, p, "BBBB")
			w.WriteHeader(503)
		default:
			t.Fatal("merged changed data")
		}
	})
	if _, e := b.upload(core.Remote{Dir: true}, p); e == nil || !strings.Contains(e.Error(), "source changed") || calls != 1 {
		t.Fatal(calls, e)
	}
	f, e := os.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = readPart(f, 0, 5, md5.New(), make([]byte, 2)); e != io.ErrUnexpectedEOF {
		t.Fatal(e)
	}
}

func TestPanRemoveOne(t *testing.T) {
	for _, tc := range []struct {
		reply string
		ok    bool
	}{
		{`{"errno":0,"info":[{"path":"/apps/Kiln/x","errno":0}]}`, true},
		{`{"errno":0,"info":[{"path":"/apps/Kiln/x","errno":-9}]}`, false},
		{`{"errno":0,"info":[{"path":"/apps/Kiln/x"}]}`, false},
		{`{"errno":0,"info":[{"path":"/apps/Kiln/other","errno":0}]}`, false},
		{`{"errno":0,"taskid":42}`, false},
	} {
		calls := 0
		b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("method") == "meta" {
				fmt.Fprint(w, `{"errno":0,"path":"/apps/Kiln/x","fs_id":77,"isdir":0}`)
				return
			}
			calls++
			if r.Method != "POST" || r.URL.Query().Get("opera") != "delete" || r.URL.Query().Get("method") != "filemanager" || r.FormValue("async") != "0" || r.FormValue("filelist") != `["/apps/Kiln/x"]` {
				t.Fatal("invalid delete")
			}
			fmt.Fprint(w, tc.reply)
		})
		req, _ := core.ParseFileRequest([]string{"remove", "bd:/x"})
		if _, err := b.removeOne(req); err != nil || calls != 0 {
			t.Fatal(err)
		}
		req.Args = append(req.Args, "--confirm", "bd:id:78")
		if _, err := b.removeOne(req); err == nil || calls != 0 {
			t.Fatal("stale ID accepted")
		}
		req.Args[3] = "bd:id:77"
		_, err := b.removeOne(req)
		if (err == nil) != tc.ok || calls != 1 {
			t.Fatal(tc, err)
		}
	}
}

func TestPanMultiAccountQuota(t *testing.T) {
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("access_token") {
		case "one":
			fmt.Fprint(w, `{"total":100,"used":15}`)
		case "two":
			fmt.Fprint(w, `{"total":300,"used":20}`)
		default:
			t.Fatal("wrong account")
		}
	})
	v := core.Vault(t.TempDir())
	names := []string{"aa", "bb", "cc"}
	b.x.Expires = time.Now().Unix() + 3600
	for i, n := range names {
		b.x.Identity = []string{"1", "2", "1"}[i]
		b.x.Access = []string{"one", "two", "one"}[i]
		if err := v.Save(n, b.x); err != nil {
			t.Fatal(err)
		}
	}
	q, err := v.Quotas(t.Context(), names)
	if err != nil || len(q) != 2 || *q[0].FreeBytes != 85 || *q[1].FreeBytes != 280 || strings.Join(q[0].Aliases, ",") != "aa,cc" {
		t.Fatal("account isolation", err)
	}
}

func TestPanRefuseFolderAndUnknown(t *testing.T) {
	for _, extra := range []string{`,"isdir":1`, ""} {
		b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Fatal("unexpected mutation")
			}
			fmt.Fprintf(w, `{"errno":0,"path":"/apps/Kiln/x","fs_id":77%s}`, extra)
		})
		req, _ := core.ParseFileRequest([]string{"remove", "bd:/x", "--confirm", "bd:id:77"})
		if _, err := b.removeOne(req); err == nil {
			t.Fatal("unsafe deletion")
		}
	}
}

func TestPanRanges(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		second := make(chan struct{}, 1)
		b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
			var lo, hi int
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &lo, &hi); err != nil {
				t.Error(err)
				return
			}
			if lo == 5 {
				second <- struct{}{}
			}
			if lo == 1 {
				select {
				case <-second:
				case <-time.After(time.Second):
					t.Error("not concurrent")
				}
			}
			if ignore && lo == 5 {
				w.WriteHeader(200)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/11", lo, hi))
			w.WriteHeader(206)
			fmt.Fprint(w, "0123456789x"[lo:hi+1])
		})
		var dst bytes.Buffer
		n, err := b.ranges("https://d.pcs.baidu.com/test", 1, 11, 4, &dst, make([]byte, 3))
		if ignore {
			if err != core.ErrMediaInterrupted || n != 4 || dst.String() != "1234" {
				t.Fatal(n, err, dst.String())
			}
		} else if err != nil || n != 10 || dst.String() != "123456789x" {
			t.Fatal(n, err, dst.String())
		}
	}
	if partSize(core.UploadState{}, 1<<30) != 4<<20 || partSize(core.UploadState{Chunk: 32 << 20}, 1<<30) != 32<<20 {
		t.Fatal("checkpoint chunk changed")
	}
}
