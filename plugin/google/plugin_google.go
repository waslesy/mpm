//go:build !no_google

package google

import (
	"context"
	"errors"
	"github.com/waslesy/mpm/core"
	"google.golang.org/api/drive/v3"
	"os"
)

func init() {
	if !core.PluginEnabled("google") {
		return
	}
	core.StoragePlugins["google"] = &core.StoragePlugin{
		Lease:     googleLease,
		LoginHelp: "mpm login google ALIAS [--client PATH] [--read-only]",
		Login: func(ctx context.Context, v core.Vault, a string, ro bool, file string) (any, error) {
			return login(v, ctx, a, ro, file)
		},
		Open: googleFiles, Quota: googleQuotas, Trash: googleTrash,
		Check: func(ctx context.Context, x core.Account, a string) (any, error) {
			s, e := googleService(x, ctx)
			if e != nil {
				return nil, e
			}
			return checkGoogle(ctx, a, s)
		},
		ClientInfo: func() map[string]bool {
			return map[string]bool{"bundled": core.BundledID != "", "environmentOverride": os.Getenv(core.GoogleClientEnv) != ""}
		},
	}
}
func googleQuotas(ctx context.Context, v core.Vault, names []string, clients map[string]core.Account) ([]core.Quota, error) {
	return storage(ctx, names, func(ctx context.Context, a string) (*drive.Service, error) { return googleService(clients[a], ctx) })
}
func googleFiles(ctx context.Context, _ core.Vault, x core.Account, _ string) (core.FileSession, error) {
	client := googleClient(x, ctx)
	s, e := service(ctx, client)
	if e != nil {
		return nil, e
	}
	c := cloud{ctx: ctx, s: s, client: client, identity: x.Identity}
	return func(req core.FileRequest) (any, error) {
		if req.Args[0] == "compare" {
			return c.compareFS().Run(ctx, req)
		}
		a, r := req.Args, req.Remote
		switch a[0] {
		case "remove":
			return c.removeOne(req)
		case "mkdir":
			return c.mkdir(r)
		case "stat":
			return c.resolve(r)
		case "cp":
			if req.RemoteSrc {
				return c.downloadAs(r, a[2], x.Identity, req.Expected)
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
		page, e := c.page(dir.Id, "", req.Token, req.Limit)
		if e != nil {
			return nil, e
		}
		return map[string]any{"account": r.Account, "files": page.Files, "nextPageToken": page.NextPageToken}, nil
	}, nil
}
