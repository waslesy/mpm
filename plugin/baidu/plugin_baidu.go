//go:build !no_baidu

package baidu

import (
	"context"
	"errors"
	"github.com/waslesy/mpm/core"
	"net/url"
)

func init() {
	if !core.PluginEnabled("baidu") {
		return
	}
	core.StoragePlugins["baidu"] = &core.StoragePlugin{
		Lease: func(ctx context.Context, v core.Vault, x core.Account, name string) (string, int64, error) {
			b, e := openPan(v, ctx, name, x)
			return b.x.Access, b.x.Expires, e
		},
		LoginHelp: "mpm login baidu ALIAS --client PATH [--read-only]",
		Login: func(ctx context.Context, v core.Vault, a string, ro bool, file string) (any, error) {
			return loginBaidu(v, ctx, a, file, ro, core.Browser)
		},
		Open: baiduFiles, Quota: baiduQuotas, Progress: baiduProgress,
	}
}
func baiduFiles(ctx context.Context, v core.Vault, x core.Account, name string) (core.FileSession, error) {
	b, e := openPan(v, ctx, name, x)
	if e != nil {
		return nil, e
	}
	return func(req core.FileRequest) (any, error) {
		if req.Args[0] == "compare" {
			return b.compareFS().Run(ctx, req)
		}
		if req.Args[0] == "remove" {
			return b.removeOne(req)
		}
		if req.Args[0] == "cp" && req.RemoteSrc {
			return b.download(req.Remote, req.Args[2], req.Expected)
		}
		return b.command(req.Args, req.Remote, req.Limit, req.Token)
	}, nil
}
func baiduQuotas(ctx context.Context, v core.Vault, names []string, clients map[string]core.Account) ([]core.Quota, error) {
	rows := []core.Quota{}
	seen := map[string]int{}
	for _, a := range names {
		x := clients[a]
		if i, ok := seen[x.Identity]; ok {
			rows[i].Aliases = append(rows[i].Aliases, a)
			continue
		}
		b, e := openPan(v, ctx, a, x)
		if e != nil {
			return nil, e
		}
		var q struct{ Total, Used int64 }
		if e = b.api("https://pan.baidu.com/api/quota", url.Values{}, nil, &q); e != nil {
			return nil, e
		}
		if q.Total <= 0 {
			return nil, errors.New("missing Baidu quota")
		}
		free := max(q.Total-q.Used, 0)
		seen[x.Identity] = len(rows)
		rows = append(rows, core.Quota{Provider: "baidu", Account: a, Aliases: []string{a}, LimitBytes: &q.Total, FreeBytes: &free, UsedBytes: q.Used, DriveBytes: q.Used})
	}
	return rows, nil
}
