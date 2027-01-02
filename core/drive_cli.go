package core

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func DriveHelp() string {
	parts := []string{"mpm --ssh HOST {ls|stat|cp|mkdir|storage|compare} ...", "mpm --ssh HOST session {status|close} ALIAS"}
	if runtime.GOOS != "windows" {
		parts = append(parts, "mpm migrate-vault")
	}
	for _, p := range StoragePlugins {
		if p.Trash != nil {
			parts = append(parts, trashHelp)
		}
		if p.Progress != nil {
			parts = append(parts, "mpm progress SRC bd:/remote-file")
		}
	}
	slices.Sort(parts)
	for _, id := range slices.Sorted(maps.Keys(StoragePlugins)) {
		p := StoragePlugins[id]
		if p.ClientInfo != nil {
			parts = append(parts, "mpm client-info")
		}
		if p.Check != nil {
			parts = append(parts, "mpm check ALIAS")
		}
		parts = append(parts, p.LoginHelp)
	}
	parts = append(parts, "accounts", "unlink ALIAS", "mpm plugins")
	if len(StoragePlugins) > 0 {
		parts = append(parts, "storage [ALIAS]", "ls ALIAS:/path [--limit 100 --page TOKEN]", "stat REMOTE", "mpm remove ALIAS:/file [--confirm ALIAS:id:FILE_ID]", "mkdir ALIAS:/new-folder", compareUsage, "cp SRC DST [--sha256 HEX]", "mpm read-batch ALIAS")
	}
	return strings.Join(parts, " | ")
}

func DriveCLI(a []string) (any, error) {
	cfg, e := os.UserConfigDir()
	if e != nil {
		return nil, e
	}
	v := Vault(filepath.Join(cfg, ConfigNamespace, "drive"))
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
	defer cancel()
	if len(a) == 3 && a[0] == "_ssh-agent" {
		return nil, runAgent(a[1], a[2])
	}
	if len(a) == 1 && a[0] == "_ssh-lease" {
		return nil, v.serveLease(ctx)
	}
	if a[0] == "--ssh" {
		host, args, err := sshArgs(a)
		if err != nil {
			return nil, err
		}
		sessionCtx, release, info, err := withSession(ctx, host, args)
		if err != nil {
			return nil, err
		}
		if info != nil {
			return info, nil
		}
		defer release()
		ctx = sessionCtx
		a = args
	}
	switch a[0] {
	case "migrate-vault":
		if len(a) == 1 {
			return migrateVault(v)
		}
	case "read-batch":
		if len(a) == 2 {
			key, e := Alias(a[1])
			if e != nil {
				return nil, e
			}
			return nil, v.readBatch(ctx, key, os.Stdin, os.Stdout, 55*time.Second)
		}
	case "plugins":
		if len(a) == 1 {
			return storageCapabilities(), nil
		}
	case "help", "--help":
		return mpmHelp(), nil
	case "empty-trash":
		return v.EmptyTrash(ctx, a[1:])
	case "progress":
		if len(a) == 3 {
			return v.UploadProgress(a[1], a[2])
		}
	case "client-info":
		if len(a) == 1 {
			if p := StoragePlugins["google"]; p != nil {
				return p.ClientInfo(), nil
			}
			return nil, errors.New("google plugin not installed")
		}
	case "login":
		if len(a) >= 3 && StoragePlugins[a[1]] != nil {
			k, e := Alias(a[2])
			if e != nil {
				return nil, e
			}
			flags := flag.NewFlagSet("login", flag.ContinueOnError)
			flags.SetOutput(io.Discard)
			file := flags.String("client", "", "desktop OAuth JSON")
			ro := flags.Bool("read-only", false, "read-only scope")
			if flags.Parse(a[3:]) != nil || flags.NArg() != 0 {
				break
			}
			if e := checkProtection(); e != nil {
				return nil, e
			}
			return StoragePlugins[a[1]].Login(ctx, v, k, *ro, *file)
		}
	case "accounts":
		if len(a) == 1 {
			return v.Names()
		}
	case "storage", "check", "unlink":
		if a[0] == "storage" && len(a) == 1 {
			names, e := v.Names()
			if e != nil {
				return nil, e
			}
			return v.queryQuotas(ctx, names, true)
		}
		if len(a) != 2 {
			break
		}
		k, e := Alias(a[1])
		if e != nil {
			return nil, e
		}
		switch a[0] {
		case "storage":
			return v.Quotas(ctx, []string{k})
		case "check":
			x, e := v.Load(k)
			if e != nil {
				return nil, e
			}
			plugin, e := storageFor(x)
			if e != nil {
				return nil, e
			}
			if plugin.Check == nil {
				return nil, errors.New("provider does not support check")
			}
			return plugin.Check(ctx, x, k)
		case "unlink":
			lock, e := LockFile(v.Path(k) + ".lock")
			if e != nil {
				return nil, e
			}
			defer lock.Close()
			if e = os.Remove(v.Path(k)); e != nil {
				return nil, e
			}
			return map[string]string{"unlinked": k}, nil
		}
	case "ls", "stat", "cp", "mkdir", "remove", "compare":
		return v.FileCommand(ctx, a)
	}
	return nil, errors.New(DriveHelp())
}

func ParseFileRequest(a []string) (FileRequest, error) {
	op := a[0]
	if op == "compare" {
		return parseCompare(a)
	}
	expected := ""
	if op == "remove" {
		if len(a) != 2 && (len(a) != 4 || a[2] != "--confirm") {
			return FileRequest{}, errors.New("mpm remove ALIAS:/file [--confirm ALIAS:id:FILE_ID]")
		}
		r, ok, err := ParseRemote(a[1])
		if err != nil || !ok || r.Dir || len(r.Parts) == 0 {
			return FileRequest{}, errors.New("remove requires one explicit remote file path")
		}
		if len(a) == 4 {
			id, ok := strings.CutPrefix(a[3], r.Account+":id:")
			if !ok || !fileID.MatchString(id) {
				return FileRequest{}, errors.New("confirm with the same account and exact file ID")
			}
		}
		return FileRequest{Args: a, Remote: r}, nil
	}
	if op == "cp" && len(a) == 5 && a[3] == "--sha256" {
		if raw, e := hex.DecodeString(a[4]); e != nil || len(raw) != 32 {
			return FileRequest{}, errors.New("expected a 64-digit SHA-256")
		}
		expected = a[4]
		a = a[:3]
	}
	if len(a) < 2 || (op == "cp" && len(a) != 3) || (op != "ls" && op != "cp" && len(a) != 2) {
		return FileRequest{}, errors.New(DriveHelp())
	}
	r, remoteSrc, e := ParseRemote(a[1])
	if e != nil {
		return FileRequest{}, e
	}
	if op == "cp" {
		dst, toCloud, e := ParseRemote(a[2])
		if e != nil {
			return FileRequest{}, e
		}
		if remoteSrc == toCloud {
			return FileRequest{}, errors.New("cp requires one local and one remote path")
		}
		if toCloud && expected != "" {
			return FileRequest{}, errors.New("--sha256 is for downloads")
		}
		if toCloud {
			r = dst
		}
	} else if !remoteSrc {
		return FileRequest{}, errors.New(DriveHelp())
	}
	var count int64
	var token string
	if op == "ls" {
		flags := flag.NewFlagSet("ls", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		limit := flags.String("limit", "100", "page size")
		flags.StringVar(&token, "page", "", "page token")
		if flags.Parse(a[2:]) != nil || flags.NArg() != 0 {
			return FileRequest{}, errors.New(DriveHelp())
		}
		count, e = strconv.ParseInt(*limit, 10, 64)
		if e != nil || count < 1 || count > 1000 {
			return FileRequest{}, errors.New("ls REMOTE [--limit 1..1000] [--page TOKEN]")
		}
	}
	return FileRequest{a, r, remoteSrc, expected, count, token}, nil
}
func (v Vault) FileCommand(ctx context.Context, a []string) (any, error) {
	req, e := ParseFileRequest(a)
	if e != nil {
		return nil, e
	}
	name := req.Remote.Account
	x, e := v.transferAccount(ctx, name)
	if e != nil {
		return nil, e
	}
	if x.ReadOnly && (a[0] == "mkdir" || !req.RemoteSrc) {
		return nil, errors.New("account is read-only")
	}
	plugin, e := storageFor(x)
	if e != nil {
		return nil, e
	}
	session, e := plugin.Open(ctx, v, x, name)
	if e != nil {
		return nil, e
	}
	return session(req)
}

func mpmHelp() map[string]string {
	return map[string]string{"drive": DriveHelp(), "local": "mpm scan DIR... | mpm lock @author/model:version FILE... | mpm record ID ROOT FILE... | mpm verify ID ROOT | mpm restore ID FILE REMOTE DEST [--ref GIT_REF]"}
}
