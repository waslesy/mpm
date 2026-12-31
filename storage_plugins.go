package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Provider registration only installs callbacks. No SDK, network or account access here.
type fileRequest struct {
	args      []string
	remote    remote
	remoteSrc bool
	expected  string
	limit     int64
	token     string
}
type fileSession func(fileRequest) (any, error)

func (r fileRequest) removal(id string, size int64, action string) (map[string]any, error) {
	confirm := r.remote.account + ":id:" + id
	if !fileID.MatchString(id) || len(r.args) == 4 && r.args[3] != confirm {
		return nil, errors.New("file identity changed; preview again")
	}
	return map[string]any{"action": action, "file": r.args[1], "bytes": size, "confirm": confirm, "preview": len(r.args) == 2}, nil
}

type storagePlugin struct {
	loginHelp  string
	login      func(context.Context, vault, string, bool, string) (any, error)
	open       func(context.Context, vault, account, string) (fileSession, error)
	quota      func(context.Context, vault, []string, map[string]account) ([]quota, error)
	check      func(context.Context, account, string) (any, error)
	trash      func(context.Context, account, string, bool) (any, error)
	progress   func(account, remote, string) (any, error)
	clientInfo func() map[string]bool
}

var storagePlugins = map[string]*storagePlugin{}

func pluginEnabled(name string) bool {
	for _, id := range strings.Split(os.Getenv("KILN_DISABLE_PLUGINS"), ",") {
		if strings.EqualFold(strings.TrimSpace(id), name) {
			return false
		}
	}
	return true
}
func storageCapabilities() map[string][]string {
	result := map[string][]string{}
	for id, p := range storagePlugins {
		ops := []string{"login", "storage", "ls", "stat", "mkdir", "upload", "download", "remove"}
		if p.check != nil {
			ops = append(ops, "check")
		}
		if p.clientInfo != nil {
			ops = append(ops, "client-info")
		}
		if p.progress != nil {
			ops = append(ops, "progress")
		}
		if p.trash != nil {
			ops = append(ops, "empty-trash")
		}
		result[id] = ops
	}
	return result
}

func storageID(x account) string {
	if x.Provider == "" {
		return "google"
	}
	return x.Provider
}
func storageFor(x account) (*storagePlugin, error) {
	id := storageID(x)
	p := storagePlugins[id]
	if p == nil {
		return nil, fmt.Errorf("storage plugin %q not installed", id)
	}
	return p, nil
}
func (v vault) quotas(ctx context.Context, names []string) ([]quota, error) {
	return v.queryQuotas(ctx, names, false)
}
func (v vault) queryQuotas(ctx context.Context, names []string, skipDisabled bool) ([]quota, error) {
	groups := map[string][]string{}
	clients := map[string]map[string]account{}
	var ids []string
	for _, a := range names {
		x, e := v.load(a)
		if e != nil {
			return nil, e
		}
		if _, e = storageFor(x); e != nil {
			if skipDisabled {
				continue
			}
			return nil, e
		}
		id := storageID(x)
		if groups[id] == nil {
			ids = append(ids, id)
			clients[id] = map[string]account{}
		}
		groups[id] = append(groups[id], a)
		clients[id][a] = x
	}
	// Preserve Google-first ordering for existing consumers.
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	rows := []quota{}
	for _, id := range ids {
		group, e := storagePlugins[id].quota(ctx, v, groups[id], clients[id])
		if e != nil {
			return nil, e
		}
		rows = append(rows, group...)
	}
	return rows, nil
}
func (v vault) uploadProgress(src, dst string) (any, error) {
	r, ok, e := parseRemote(dst)
	if e != nil || !ok || r.id != "" {
		return nil, errors.New("expected a remote destination path")
	}
	x, e := v.load(r.account)
	if e != nil {
		return nil, e
	}
	p, e := storageFor(x)
	if e != nil {
		return nil, e
	}
	if p.progress == nil {
		return nil, errors.New("storage plugin has no local upload progress")
	}
	return p.progress(x, r, src)
}

const trashHelp = "mpm empty-trash ALIAS [--confirm ALIAS]"

func (v vault) emptyTrash(ctx context.Context, args []string) (any, error) {
	if len(args) != 1 && (len(args) != 3 || args[1] != "--confirm") {
		return nil, errors.New(trashHelp)
	}
	name, e := alias(args[0])
	if e != nil {
		return nil, e
	}
	commit := len(args) == 3
	if commit {
		confirm, err := alias(args[2])
		if err != nil || confirm != name {
			return nil, errors.New("confirmation must match the account alias")
		}
	}
	x, e := v.load(name)
	if e != nil {
		return nil, e
	}
	if commit && x.ReadOnly {
		return nil, errors.New("account is read-only")
	}
	p, e := storageFor(x)
	if e != nil {
		return nil, e
	}
	if p.trash == nil {
		return nil, errors.New("empty-trash unsupported by this storage plugin; use the provider app")
	}
	return p.trash(ctx, x, name, commit)
}
