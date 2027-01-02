package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Provider registration only installs callbacks. No SDK, network or account access here.
type FileRequest struct {
	Args      []string
	Remote    Remote
	RemoteSrc bool
	Expected  string
	Limit     int64
	Token     string
}
type FileSession func(FileRequest) (any, error)

func (r FileRequest) Removal(id string, size int64, action string) (map[string]any, error) {
	confirm := r.Remote.Account + ":id:" + id
	if !fileID.MatchString(id) || len(r.Args) == 4 && r.Args[3] != confirm {
		return nil, errors.New("file identity changed; preview again")
	}
	return map[string]any{"action": action, "file": r.Args[1], "bytes": size, "confirm": confirm, "preview": len(r.Args) == 2}, nil
}

type StoragePlugin struct {
	Lease      func(context.Context, Vault, Account, string) (string, int64, error)
	LoginHelp  string
	Login      func(context.Context, Vault, string, bool, string) (any, error)
	Open       func(context.Context, Vault, Account, string) (FileSession, error)
	Quota      func(context.Context, Vault, []string, map[string]Account) ([]Quota, error)
	Check      func(context.Context, Account, string) (any, error)
	Trash      func(context.Context, Account, string, bool) (any, error)
	Progress   func(Account, Remote, string) (any, error)
	ClientInfo func() map[string]bool
}

var StoragePlugins = map[string]*StoragePlugin{}

func PluginEnabled(name string) bool {
	for _, id := range strings.Split(os.Getenv("KILN_DISABLE_PLUGINS"), ",") {
		if strings.EqualFold(strings.TrimSpace(id), name) {
			return false
		}
	}
	return true
}
func storageCapabilities() map[string][]string {
	result := map[string][]string{}
	for id, p := range StoragePlugins {
		ops := []string{"login", "storage", "ls", "stat", "mkdir", "upload", "download", "remove", "compare"}
		if p.Check != nil {
			ops = append(ops, "check")
		}
		if p.ClientInfo != nil {
			ops = append(ops, "client-info")
		}
		if p.Progress != nil {
			ops = append(ops, "progress")
		}
		if p.Trash != nil {
			ops = append(ops, "empty-trash")
		}
		result[id] = ops
	}
	return result
}

func storageID(x Account) string {
	if x.Provider == "" {
		return "google"
	}
	return x.Provider
}
func storageFor(x Account) (*StoragePlugin, error) {
	id := storageID(x)
	p := StoragePlugins[id]
	if p == nil {
		return nil, fmt.Errorf("storage plugin %q not installed", id)
	}
	return p, nil
}
func (v Vault) Quotas(ctx context.Context, names []string) ([]Quota, error) {
	return v.queryQuotas(ctx, names, false)
}
func (v Vault) queryQuotas(ctx context.Context, names []string, skipDisabled bool) ([]Quota, error) {
	groups := map[string][]string{}
	clients := map[string]map[string]Account{}
	var ids []string
	for _, a := range names {
		x, e := v.transferAccount(ctx, a)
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
			clients[id] = map[string]Account{}
		}
		groups[id] = append(groups[id], a)
		clients[id][a] = x
	}
	// Preserve Google-first ordering for existing consumers.
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	rows := []Quota{}
	for _, id := range ids {
		group, e := StoragePlugins[id].Quota(ctx, v, groups[id], clients[id])
		if e != nil {
			return nil, e
		}
		rows = append(rows, group...)
	}
	return rows, nil
}
func (v Vault) UploadProgress(src, dst string) (any, error) {
	r, ok, e := ParseRemote(dst)
	if e != nil || !ok || r.ID != "" {
		return nil, errors.New("expected a remote destination path")
	}
	x, e := v.Load(r.Account)
	if e != nil {
		return nil, e
	}
	p, e := storageFor(x)
	if e != nil {
		return nil, e
	}
	if p.Progress == nil {
		return nil, errors.New("storage plugin has no local upload progress")
	}
	return p.Progress(x, r, src)
}

const trashHelp = "mpm empty-trash ALIAS [--confirm ALIAS]"

func (v Vault) EmptyTrash(ctx context.Context, args []string) (any, error) {
	if len(args) != 1 && (len(args) != 3 || args[1] != "--confirm") {
		return nil, errors.New(trashHelp)
	}
	name, e := Alias(args[0])
	if e != nil {
		return nil, e
	}
	commit := len(args) == 3
	if commit {
		confirm, err := Alias(args[2])
		if err != nil || confirm != name {
			return nil, errors.New("confirmation must match the account alias")
		}
	}
	x, e := v.Load(name)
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
	if p.Trash == nil {
		return nil, errors.New("empty-trash unsupported by this storage plugin; use the provider app")
	}
	return p.Trash(ctx, x, name, commit)
}
