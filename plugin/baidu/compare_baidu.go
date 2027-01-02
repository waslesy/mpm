//go:build !no_baidu

package baidu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"net/http"
	"net/url"
	"path"
)

func panObject(f panFile) core.CompareObject {
	o := core.CompareObject{ID: f.ID.String(), Name: path.Base(f.Path), Size: f.Size, Dir: f.Dir == 1}
	if f.CloudHash != "" && f.Modified > 0 {
		o.Revision = fmt.Sprintf("%s:%d:%s", f.CloudHash, f.Modified, f.Path)
	}
	return o
}
func (b pan) compareFS() core.CompareFS {
	return core.CompareFS{Provider: "baidu", Identity: b.x.Identity,
		Stat: func(r core.Remote, blocks bool) (core.CompareObject, error) {
			f, _, e := b.lookup(r, false, true)
			if e != nil {
				return core.CompareObject{}, e
			}
			o := panObject(f)
			if !blocks || o.Dir {
				return o, nil
			}
			// Only the path endpoint returns the full block list. Bind it back to the original ID.
			var res struct {
				Info []struct {
					panFile
					Errno  int
					Blocks json.RawMessage `json:"block_list"`
				}
			}
			paths, _ := json.Marshal([]string{f.Path})
			e = b.api(panAPI+"file", url.Values{"method": {"filemetas"}}, url.Values{"target": {string(paths)}, "blocks": {"1"}, "dlink": {"0"}}, &res)
			if e != nil {
				return o, e
			}
			if len(res.Info) != 1 {
				return o, errors.New("missing Baidu block metadata")
			}
			i := res.Info[0]
			if i.Errno != 0 || i.ID != f.ID || i.Path != f.Path || i.Size != f.Size || i.Dir != 0 || i.Modified != 0 && f.Modified != 0 && i.Modified != f.Modified {
				return o, errors.New("Baidu block metadata changed")
			}
			var parts []string
			if json.Unmarshal(i.Blocks, &parts) == nil {
				o.Blocks = parts
			}
			return o, nil
		},
		List: func(dir core.CompareObject) ([]core.CompareObject, error) {
			f, _, e := b.lookup(core.Remote{ID: dir.ID}, false, true)
			if e != nil {
				return nil, e
			}
			if f.Dir != 1 {
				return nil, errors.New("Baidu directory changed")
			}
			var files []core.CompareObject
			seen := map[string]bool{}
			for start := 0; ; start += 1000 {
				var page struct{ List []panFile }
				e = b.api(panAPI+"file", url.Values{"method": {"list"}, "dir": {f.Path}, "start": {fmt.Sprint(start)}, "limit": {"1000"}}, nil, &page)
				if e != nil {
					return nil, e
				}
				if page.List == nil {
					return nil, errors.New("missing Baidu directory listing")
				}
				for _, v := range page.List {
					if !b.inside(v.Path) || path.Dir(v.Path) != f.Path || seen[v.ID.String()] {
						return nil, errors.New("unexpected Baidu list entry")
					}
					seen[v.ID.String()] = true
					files = append(files, panObject(v))
				}
				if len(page.List) < 1000 {
					return files, nil
				}
			}
		},
		Media: func(ctx context.Context, o core.CompareObject) (*http.Response, error) {
			lookup := b
			lookup.ctx = ctx
			f, link, e := lookup.lookup(core.Remote{ID: o.ID}, true, true)
			if e != nil {
				return nil, e
			}
			if f.Dir != 0 || f.Size != o.Size || panObject(f).Revision != o.Revision || !baiduURL(link) {
				return nil, errors.New("Baidu file changed or missing HTTPS download link")
			}
			return b.openMedia(ctx, link, 0, -1)
		}}
}
