//go:build !no_google

package main

import (
	"context"
	"errors"
	"google.golang.org/api/drive/v3"
	"os"
)

func init() {
	if !pluginEnabled("google") {
		return
	}
	storagePlugins["google"] = &storagePlugin{
		loginHelp: "mpm login google ALIAS [--client PATH] [--read-only]",
		login: func(ctx context.Context, v vault, a string, ro bool, file string) (any, error) {
			return v.login(ctx, a, ro, file)
		},
		open: googleFiles, quota: googleQuotas, trash: googleTrash,
		check: func(ctx context.Context, x account, a string) (any, error) {
			s, e := x.google(ctx)
			if e != nil {
				return nil, e
			}
			return checkGoogle(ctx, a, s)
		},
		clientInfo: func() map[string]bool {
			return map[string]bool{"bundled": bundledID != "", "environmentOverride": os.Getenv(googleClientEnv) != ""}
		},
	}
}
func googleQuotas(ctx context.Context, v vault, names []string, clients map[string]account) ([]quota, error) {
	return storage(ctx, names, func(ctx context.Context, a string) (*drive.Service, error) { return clients[a].google(ctx) })
}
func googleFiles(ctx context.Context, _ vault, x account, _ string) (fileSession, error) {
	client := x.googleClient(ctx)
	s, e := service(ctx, client)
	if e != nil {
		return nil, e
	}
	c := cloud{ctx: ctx, s: s, client: client, identity: x.Identity}
	return func(req fileRequest) (any, error) {
		a, r := req.args, req.remote
		switch a[0] {
		case "remove":
			return c.removeOne(req)
		case "mkdir":
			return c.mkdir(r)
		case "stat":
			return c.resolve(r)
		case "cp":
			if req.remoteSrc {
				return c.downloadAs(r, a[2], x.Identity, req.expected)
			}
			return c.upload(a[1], r)
		}
		dir, e := c.resolve(r)
		if e != nil {
			return nil, e
		}
		if dir.MimeType != folder {
			return nil, errors.New("ls requires a folder")
		}
		page, e := c.page(dir.Id, "", req.token, req.limit)
		if e != nil {
			return nil, e
		}
		return map[string]any{"account": r.account, "files": page.Files, "nextPageToken": page.NextPageToken}, nil
	}, nil
}
