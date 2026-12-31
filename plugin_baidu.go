//go:build !no_baidu

package main

import (
	"context"
	"errors"
	"net/url"
)

func init() {
	if !pluginEnabled("baidu") {
		return
	}
	storagePlugins["baidu"] = &storagePlugin{
		loginHelp: "mpm login baidu ALIAS --client PATH [--read-only]",
		login: func(ctx context.Context, v vault, a string, ro bool, file string) (any, error) {
			return v.loginBaidu(ctx, a, file, ro, browser)
		},
		open: baiduFiles, quota: baiduQuotas, progress: baiduProgress,
	}
}
func baiduFiles(ctx context.Context, v vault, x account, name string) (fileSession, error) {
	b, e := v.openPan(ctx, name, x)
	if e != nil {
		return nil, e
	}
	return func(req fileRequest) (any, error) {
		if req.args[0] == "remove" {
			return b.removeOne(req)
		}
		if req.args[0] == "cp" && req.remoteSrc {
			return b.download(req.remote, req.args[2], req.expected)
		}
		return b.command(req.args, req.remote, req.limit, req.token)
	}, nil
}
func baiduQuotas(ctx context.Context, v vault, names []string, clients map[string]account) ([]quota, error) {
	rows := []quota{}
	seen := map[string]int{}
	for _, a := range names {
		x := clients[a]
		if i, ok := seen[x.Identity]; ok {
			rows[i].Aliases = append(rows[i].Aliases, a)
			continue
		}
		b, e := v.openPan(ctx, a, x)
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
		rows = append(rows, quota{Provider: "baidu", Account: a, Aliases: []string{a}, LimitBytes: &q.Total, FreeBytes: &free, UsedBytes: q.Used, DriveBytes: q.Used})
	}
	return rows, nil
}
