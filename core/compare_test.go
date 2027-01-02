package core

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func compareInput(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "local.bin")
	if e := os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestCompareLayouts(t *testing.T) {
	for _, w := range []int{4, 8, 16, 32} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			n := w << 20
			b := make([]byte, n+1)
			b[n] = 17
			p := compareInput(t, b)
			o := CompareObject{ID: "1", Size: int64(len(b)), Blocks: []string{fmt.Sprintf("%x", md5.Sum(b[:n])), fmt.Sprintf("%x", md5.Sum(b[n:]))}}
			fs := CompareFS{}
			r, e := fs.one(t.Context(), p, o, false)
			if e != nil || r.Status != "match" || r.BlockSize != int64(n) || r.Matched != 2 || r.Downloaded != 0 || r.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) {
				t.Fatal(r, e)
			}
			o.Blocks[1] = strings.Repeat("0", 32)
			r, e = fs.one(t.Context(), p, o, false)
			if e != nil || r.Status != "different" || r.Matched != 1 {
				t.Fatal(r, e)
			}
		})
	}
}
func TestCompareIncompleteAndHistory(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(v, dir)
	}
	fs := CompareFS{Provider: "baidu", Identity: "test"}
	b := []byte("single")
	p := compareInput(t, b)
	o := CompareObject{ID: "1", Revision: "version", Size: int64(len(b)), Blocks: []string{fmt.Sprintf("%x", md5.Sum(b))}}
	fs.Stat = func(Remote, bool) (CompareObject, error) { return o, nil }
	req, e := parseCompare([]string{"compare", p, "bd:/file"})
	if e != nil {
		t.Fatal(e)
	}
	r, e := fs.Run(t.Context(), req)
	if e != nil || !r.ContentMatch || r.ExitCode() != 0 {
		t.Fatal(r, e)
	}
	for _, bad := range [][]string{nil, {"bad"}, {strings.Repeat("a", 32), strings.Repeat("b", 32)}} {
		o.Blocks = bad
		r, e = fs.Run(t.Context(), req)
		if e != nil || r.ContentMatch || r.ExitCode() != 2 || r.Files[0].Status != "unverified" || !r.Files[0].Previous {
			t.Fatal(r, e)
		}
	}
	o.Revision = "changed"
	r, e = fs.Run(t.Context(), req)
	if e != nil || r.Files[0].Previous {
		t.Fatal(r, e)
	}
	fs.Stat = func(_ Remote, blocks bool) (CompareObject, error) {
		if !blocks {
			o.Revision = "new"
		}
		return o, nil
	}
	if _, e = fs.Run(t.Context(), req); e == nil {
		t.Fatal("accepted a changed version")
	}
}
func TestCompareStream(t *testing.T) {
	b := []byte("abc")
	p := compareInput(t, b)
	o := CompareObject{ID: "2", Size: 3}
	fs := CompareFS{}
	for _, data := range []string{"abc", "def", "ab", "abcd"} {
		fs.Media = func(context.Context, CompareObject) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(data))}, nil
		}
		r, e := fs.one(t.Context(), p, o, true)
		if len(data) != 3 {
			if e == nil {
				t.Fatal("accepted invalid length")
			}
			continue
		}
		if e != nil || r.Downloaded != 3 || (r.Status == "match") != (data == "abc") {
			t.Fatal(r, e)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatal("unexpected disk copy")
	}
}
func TestCompareTreeAndArgs(t *testing.T) {
	for _, args := range [][]string{{"compare", "x", "bd:/a", "--delete"}, {"compare", "x", "bd:/a", "--download", "--download"}, {"compare", "bd:/a", "bd:/b"}, {"compare", "x", "bd:/"}} {
		if _, e := ParseFileRequest(args); e == nil {
			t.Fatal(args)
		}
	}
	_, args, e := sshArgs([]string{"--ssh", "trusted", "compare", "local", "bd:/", "--recursive"})
	if e != nil {
		t.Fatal(e)
	}
	args[1] = filepath.Dir(compareInput(t, []byte("abc")))
	req, e := ParseFileRequest(args)
	if e != nil || !req.RemoteSrc {
		t.Fatal(req, e)
	}
	fs := CompareFS{Stat: func(Remote, bool) (CompareObject, error) { return CompareObject{ID: "root", Dir: true}, nil }}
	list := []CompareObject{{ID: "2", Name: "only.bin"}}
	fs.List = func(CompareObject) ([]CompareObject, error) { return list, nil }
	r, e := fs.Run(t.Context(), req)
	if e != nil || r.ContentMatch || len(r.Files) != 2 || r.Files[0].Status != "local-only" || r.Files[1].Status != "remote-only" {
		t.Fatal(r, e)
	}
	list = append(list, list[0])
	if _, e = fs.Run(t.Context(), req); e == nil {
		t.Fatal("ambiguous remote names")
	}
}
