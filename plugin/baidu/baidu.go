//go:build !no_baidu

package baidu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

type panFile struct {
	ID        json.Number `json:"fs_id"`
	Path      string      `json:"path"`
	Size      int64       `json:"size"`
	Dir       int         `json:"isdir"`
	CloudHash string      `json:"md5,omitempty"`
	Modified  int64       `json:"server_mtime,omitempty"`
}

func (b pan) root() string {
	if b.x.Roots != "" {
		return "/"
	}
	return "/apps/" + b.x.AppName
}
func (b pan) path(r core.Remote) string { return path.Join(b.root(), strings.Join(r.Parts, "/")) }
func (b pan) inside(p string) bool {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	for _, root := range b.roots() {
		if root == "/" || p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
}
func (b pan) stat(r core.Remote, download bool) (panFile, string, error) {
	return b.lookup(r, download, false)
}
func (b pan) lookup(r core.Remote, download, requireType bool) (panFile, string, error) {
	type entry struct {
		panFile
		Kind  *int `json:"isdir"`
		Dlink string
		Errno int
	}
	var res struct {
		entry
		List []entry
		Info []entry
	}
	if r.ID == "" && !b.inside(b.path(r)) {
		return panFile{}, "", errors.New("outside Baidu directory grant")
	}
	endpoint := panAPI + "file"
	q := url.Values{"method": {"meta"}, "path": {b.path(r)}}
	if r.ID != "" {
		if _, e := strconv.ParseUint(r.ID, 10, 64); e != nil {
			return panFile{}, "", errors.New("expected numeric Baidu fs_id")
		}
		endpoint = panAPI + "multimedia"
		q = url.Values{"method": {"filemetas"}, "fsids": {"[" + r.ID + "]"}}
	}
	if download {
		q.Set("dlink", "1")
	}
	if e := b.api(endpoint, q, nil, &res); e != nil {
		return panFile{}, "", e
	}
	f := res.entry
	if len(res.List) == 1 {
		f = res.List[0]
	} else if len(res.Info) == 1 {
		f = res.Info[0]
	}
	if f.Kind != nil {
		f.Dir = *f.Kind
	} else if requireType {
		return panFile{}, "", errors.New("Baidu file type unavailable")
	}
	if f.Errno != 0 || f.ID == "" || !b.inside(f.Path) || (r.ID != "" && string(f.ID) != r.ID) || (r.ID == "" && f.Path != b.path(r)) || r.Dir && f.Dir != 1 {
		return panFile{}, "", errors.New("Baidu item missing or mismatched")
	}
	return f.panFile, f.Dlink, nil
}
func (b pan) command(a []string, r core.Remote, limit int64, token string) (any, error) {
	p := b.path(r)
	if r.ID == "" && !b.inside(p) {
		if a[0] == "ls" && p == "/" {
			return map[string]any{"account": r.Account, "authorizedPaths": b.roots()}, nil
		}
		return nil, errors.New("outside Baidu directory grant")
	}
	switch a[0] {
	case "stat":
		f, _, e := b.stat(r, false)
		return f, e
	case "mkdir":
		if len(r.Parts) == 0 {
			return nil, errors.New("mkdir requires a new folder path")
		}
		var f panFile
		e := b.api(panAPI+"file", url.Values{"method": {"create"}}, url.Values{"path": {p}, "isdir": {"1"}, "size": {"0"}, "rtype": {"0"}}, &f)
		if e == nil && (f.ID == "" || f.Path != p) {
			return nil, errors.New("Baidu mkdir unconfirmed")
		}
		return f, e
	case "cp":
		return b.upload(r, a[1])
	}
	if r.ID != "" {
		dir, _, e := b.stat(r, false)
		if e != nil {
			return nil, e
		}
		if dir.Dir != 1 {
			return nil, errors.New("ls requires a directory")
		}
		p = dir.Path
	}
	if token == "" {
		token = "0"
	}
	start, e := strconv.ParseInt(token, 10, 32)
	if e != nil || start < 0 {
		return nil, errors.New("invalid Baidu page offset")
	}
	var result struct{ List []panFile }
	q := url.Values{"method": {"list"}, "dir": {p}, "start": {token}, "limit": {strconv.FormatInt(limit, 10)}}
	if e = b.api(panAPI+"file", q, nil, &result); e != nil {
		return nil, e
	}
	for _, f := range result.List {
		if !b.inside(f.Path) || path.Dir(f.Path) != p {
			return nil, errors.New("unexpected Baidu list path")
		}
	}
	next := ""
	if int64(len(result.List)) == limit {
		next = strconv.FormatInt(start+limit, 10)
	}
	return map[string]any{"account": r.Account, "files": result.List, "nextPageToken": next}, nil
}
func (b pan) download(r core.Remote, dst, expected string) (any, error) {
	f, raw, e := b.stat(r, true)
	if e != nil {
		return nil, e
	}
	if raw == "" && r.ID == "" && f.Dir == 0 {
		// The path endpoint may omit dlink even when requested. Use the verified fs_id.
		byID, link, err := b.stat(core.Remote{Account: r.Account, ID: f.ID.String()}, true)
		if err != nil {
			return nil, err
		}
		if byID.Path != f.Path || byID.Size != f.Size {
			return nil, errors.New("Baidu file changed during lookup")
		}
		f, raw = byID, link
	}
	if f.Dir != 0 || !baiduURL(raw) {
		return nil, errors.New("missing Baidu HTTPS download link")
	}
	name := path.Base(f.Path)
	dst, e = core.TargetPath(dst, name)
	if e != nil {
		return nil, e
	}
	meta := core.DownloadFile{ID: string(f.ID), Name: name, Size: f.Size, SHA256: strings.ToLower(expected)}
	if expected == "" && f.CloudHash != "" {
		meta.Revision = fmt.Sprintf("baidu:%s:%d", f.CloudHash, f.Modified)
	}
	var chunk int64
	if f.Size >= 32<<20 && core.ResumableDownload(meta) && os.Getenv("KILN_PAN_SERIAL") != "1" {
		chunk, _ = b.chunkSize(min(f.Size, 4<<30))
	}
	get := func(ctx context.Context, offset int64) (*http.Response, error) {
		resp, err := b.openMedia(ctx, raw, offset, -1)
		if err != nil || (resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusGone) {
			return resp, err
		}
		resp.Body.Close()
		lookup := b
		lookup.ctx = ctx
		fresh, link, err := lookup.stat(core.Remote{Account: r.Account, ID: f.ID.String()}, true)
		if errors.Is(err, errPanNetwork) {
			return nil, core.ErrMediaInterrupted
		}
		if err != nil {
			return nil, err
		}
		if fresh.Path != f.Path || fresh.Dir != 0 || fresh.Size != f.Size || fresh.Modified != f.Modified || fresh.CloudHash != f.CloudHash {
			return nil, errors.New("Baidu file changed while refreshing download link")
		}
		if !baiduURL(link) {
			return nil, errors.New("invalid refreshed Baidu download link")
		}
		raw = link
		return b.openMedia(ctx, raw, offset, -1)
	}
	got, e := core.ReceiveWith(b.ctx, r.Account, "baidu:"+b.x.Identity+":"+b.x.Client, dst, meta, func(w io.Writer, buf []byte, offset int64) (int64, error) {
		var n int64
		if chunk > 0 && f.Size-offset > chunk {
			var err error
			n, err = b.ranges(raw, offset, f.Size, chunk, w, buf)
			if !errors.Is(err, core.ErrMediaInterrupted) || b.ctx.Err() != nil {
				return n, err
			}
			chunk = 0
		}
		m, err := core.ReadMedia(b.ctx, get, w, buf, offset+n, f.Size, 90*time.Second)
		return n + m, err
	})
	if e != nil {
		return nil, e
	}
	return panReceipt(r.Account, f, got.SHA256), nil
}
func (b pan) openMedia(ctx context.Context, raw string, offset, end int64) (*http.Response, error) {
	u, _ := url.Parse(raw)
	q := u.Query()
	access, tokenErr := core.SessionAccess(b.ctx, b.x)
	if tokenErr != nil {
		return nil, tokenErr
	}
	q.Set("access_token", access)
	u.RawQuery = q.Encode()
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, errors.New("invalid Baidu download link")
	}
	req.Header.Set("User-Agent", "pan.baidu.com")
	if end >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end))
	} else if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	c := http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Referer")
		if len(via) > 8 || !baiduURL(req.URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, e := c.Do(req)
	if e != nil {
		return nil, core.ErrMediaInterrupted
	}
	return resp, nil
}
func panReceipt(a string, f panFile, h string) any {
	return struct {
		core.Receipt
		HashSource string
	}{core.Receipt{Account: a, ID: string(f.ID), Name: path.Base(f.Path), SHA256: h, Bytes: f.Size}, "local"}
}

// Baidu accepts paths, not conditional IDs. Re-resolve before the single POST.
func (b pan) removeOne(req core.FileRequest) (any, error) {
	r := req.Remote
	if b.x.Roots != "" {
		return nil, errors.New("Baidu remove requires an application-directory binding")
	}
	f, _, err := b.lookup(r, false, true)
	if err != nil {
		return nil, err
	}
	if f.Dir != 0 || f.Path == b.root() || f.ID == "0" {
		return nil, errors.New("expected one Baidu file")
	}
	out, err := req.Removal(string(f.ID), f.Size, "delete")
	if err != nil || len(req.Args) == 2 {
		return out, err
	}
	paths, _ := json.Marshal([]string{f.Path})
	var result struct {
		Info []struct {
			Path  string
			Errno *int
		}
		TaskID json.Number
	}
	err = b.api(panAPI+"file", url.Values{"method": {"filemanager"}, "opera": {"delete"}}, url.Values{"async": {"0"}, "filelist": {string(paths)}}, &result)
	if err != nil {
		return nil, fmt.Errorf("Baidu delete unconfirmed; check path before retrying: %w", err)
	}
	if result.TaskID != "" && result.TaskID != "0" || len(result.Info) != 1 || result.Info[0].Path != f.Path || result.Info[0].Errno == nil || *result.Info[0].Errno != 0 {
		return nil, errors.New("Baidu delete missing successful per-file acknowledgement; check path")
	}
	out["deleteAcknowledged"] = true
	return out, nil
}

// Only the contiguous prefix reaches the checkpoint. Buffer at most one later range.
func (b pan) ranges(raw string, start, size, chunk int64, w io.Writer, buf []byte) (int64, error) {
	later := make([]byte, chunk)
	off := start
	for off < size {
		mid := min(off+chunk, size)
		end := min(mid+chunk, size)
		ctx, cancel := context.WithCancel(b.ctx)
		done := make(chan error, 1)
		if end > mid {
			go func() { _, err := b.segment(ctx, raw, mid, end, size, nil, later[:end-mid]); done <- err }()
		}
		n, err := b.segment(ctx, raw, off, mid, size, w, buf)
		off += n
		if err != nil {
			cancel()
		}
		if end > mid {
			next := <-done
			if err == nil {
				err = next
			}
		}
		cancel()
		if err != nil {
			return off - start, err
		}
		if end > mid {
			written, err := w.Write(later[:end-mid])
			off += int64(written)
			if err != nil {
				return off - start, err
			}
		}
	}
	return off - start, nil
}

func (b pan) segment(parent context.Context, raw string, start, end, size int64, w io.Writer, buf []byte) (int64, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	const idle = 90 * time.Second
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	resp, err := b.openMedia(ctx, raw, start, end-1)
	if err != nil {
		return 0, core.ErrMediaInterrupted
	}
	defer resp.Body.Close()
	if resp.StatusCode != 206 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end-1, size) || resp.ContentLength >= 0 && resp.ContentLength != end-start {
		return 0, core.ErrMediaInterrupted
	}
	reader := core.NewActiveReader(resp.Body, timer, idle)
	if w == nil {
		if _, err := io.ReadFull(reader, buf); err != nil {
			return 0, core.ErrMediaInterrupted
		}
		return end - start, nil
	}
	n, err := io.CopyBuffer(w, io.LimitReader(reader, end-start), buf)
	var local *os.PathError
	if errors.As(err, &local) {
		return n, err
	}
	if n != end-start {
		return n, core.ErrMediaInterrupted
	}
	return n, nil
}
