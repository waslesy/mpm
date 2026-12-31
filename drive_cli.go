package main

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

func driveHelp() string {
	var parts []string
	if runtime.GOOS != "windows" {
		parts = append(parts, "mpm migrate-vault")
	}
	for _, p := range storagePlugins {
		if p.trash != nil {
			parts = append(parts, trashHelp)
		}
		if p.progress != nil {
			parts = append(parts, "mpm progress SRC bd:/remote-file")
		}
	}
	slices.Sort(parts)
	for _, id := range slices.Sorted(maps.Keys(storagePlugins)) {
		p := storagePlugins[id]
		if p.clientInfo != nil {
			parts = append(parts, "mpm client-info")
		}
		if p.check != nil {
			parts = append(parts, "mpm check ALIAS")
		}
		parts = append(parts, p.loginHelp)
	}
	parts = append(parts, "accounts", "unlink ALIAS", "mpm plugins")
	if len(storagePlugins) > 0 {
		parts = append(parts, "storage [ALIAS]", "ls ALIAS:/path [--limit 100 --page TOKEN]", "stat REMOTE", "mpm remove ALIAS:/file [--confirm ALIAS:id:FILE_ID]", "mkdir ALIAS:/new-folder", "cp SRC DST [--sha256 HEX]", "mpm read-batch ALIAS")
	}
	return strings.Join(parts, " | ")
}

func driveCLI(a []string) (any, error) {
	cfg, e := os.UserConfigDir()
	if e != nil {
		return nil, e
	}
	v := vault(filepath.Join(cfg, configNamespace, "drive"))
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
	defer cancel()
	switch a[0] {
	case "migrate-vault":
		if len(a) == 1 {
			return migrateVault(v)
		}
	case "read-batch":
		if len(a) == 2 {
			key, e := alias(a[1])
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
		return v.emptyTrash(ctx, a[1:])
	case "progress":
		if len(a) == 3 {
			return v.uploadProgress(a[1], a[2])
		}
	case "client-info":
		if len(a) == 1 {
			if p := storagePlugins["google"]; p != nil {
				return p.clientInfo(), nil
			}
			return nil, errors.New("google plugin not installed")
		}
	case "login":
		if len(a) >= 3 && storagePlugins[a[1]] != nil {
			k, e := alias(a[2])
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
			return storagePlugins[a[1]].login(ctx, v, k, *ro, *file)
		}
	case "accounts":
		if len(a) == 1 {
			return v.names()
		}
	case "storage", "check", "unlink":
		if a[0] == "storage" && len(a) == 1 {
			names, e := v.names()
			if e != nil {
				return nil, e
			}
			return v.queryQuotas(ctx, names, true)
		}
		if len(a) != 2 {
			break
		}
		k, e := alias(a[1])
		if e != nil {
			return nil, e
		}
		switch a[0] {
		case "storage":
			return v.quotas(ctx, []string{k})
		case "check":
			x, e := v.load(k)
			if e != nil {
				return nil, e
			}
			plugin, e := storageFor(x)
			if e != nil {
				return nil, e
			}
			if plugin.check == nil {
				return nil, errors.New("provider does not support check")
			}
			return plugin.check(ctx, x, k)
		case "unlink":
			lock, e := lockFile(v.path(k) + ".lock")
			if e != nil {
				return nil, e
			}
			defer lock.Close()
			if e = os.Remove(v.path(k)); e != nil {
				return nil, e
			}
			return map[string]string{"unlinked": k}, nil
		}
	case "ls", "stat", "cp", "mkdir", "remove":
		return v.fileCommand(ctx, a)
	}
	return nil, errors.New(driveHelp())
}

func parseFileRequest(a []string) (fileRequest, error) {
	op := a[0]
	expected := ""
	if op == "remove" {
		if len(a) != 2 && (len(a) != 4 || a[2] != "--confirm") {
			return fileRequest{}, errors.New("mpm remove ALIAS:/file [--confirm ALIAS:id:FILE_ID]")
		}
		r, ok, err := parseRemote(a[1])
		if err != nil || !ok || r.dir || len(r.parts) == 0 {
			return fileRequest{}, errors.New("remove requires one explicit remote file path")
		}
		if len(a) == 4 {
			id, ok := strings.CutPrefix(a[3], r.account+":id:")
			if !ok || !fileID.MatchString(id) {
				return fileRequest{}, errors.New("confirm with the same account and exact file ID")
			}
		}
		return fileRequest{args: a, remote: r}, nil
	}
	if op == "cp" && len(a) == 5 && a[3] == "--sha256" {
		if raw, e := hex.DecodeString(a[4]); e != nil || len(raw) != 32 {
			return fileRequest{}, errors.New("expected a 64-digit SHA-256")
		}
		expected = a[4]
		a = a[:3]
	}
	if len(a) < 2 || (op == "cp" && len(a) != 3) || (op != "ls" && op != "cp" && len(a) != 2) {
		return fileRequest{}, errors.New(driveHelp())
	}
	r, remoteSrc, e := parseRemote(a[1])
	if e != nil {
		return fileRequest{}, e
	}
	if op == "cp" {
		dst, toCloud, e := parseRemote(a[2])
		if e != nil {
			return fileRequest{}, e
		}
		if remoteSrc == toCloud {
			return fileRequest{}, errors.New("cp requires one local and one remote path")
		}
		if toCloud && expected != "" {
			return fileRequest{}, errors.New("--sha256 is for downloads")
		}
		if toCloud {
			r = dst
		}
	} else if !remoteSrc {
		return fileRequest{}, errors.New(driveHelp())
	}
	var count int64
	var token string
	if op == "ls" {
		flags := flag.NewFlagSet("ls", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		limit := flags.String("limit", "100", "page size")
		flags.StringVar(&token, "page", "", "page token")
		if flags.Parse(a[2:]) != nil || flags.NArg() != 0 {
			return fileRequest{}, errors.New(driveHelp())
		}
		count, e = strconv.ParseInt(*limit, 10, 64)
		if e != nil || count < 1 || count > 1000 {
			return fileRequest{}, errors.New("ls REMOTE [--limit 1..1000] [--page TOKEN]")
		}
	}
	return fileRequest{a, r, remoteSrc, expected, count, token}, nil
}
func (v vault) fileCommand(ctx context.Context, a []string) (any, error) {
	req, e := parseFileRequest(a)
	if e != nil {
		return nil, e
	}
	name := req.remote.account
	x, e := v.load(name)
	if e != nil {
		return nil, e
	}
	if x.ReadOnly && (a[0] == "mkdir" || !req.remoteSrc) {
		return nil, errors.New("account is read-only")
	}
	plugin, e := storageFor(x)
	if e != nil {
		return nil, e
	}
	session, e := plugin.open(ctx, v, x, name)
	if e != nil {
		return nil, e
	}
	return session(req)
}

func mpmHelp() map[string]string {
	return map[string]string{"drive": driveHelp(), "local": "mpm scan DIR... | mpm lock @author/model:version FILE... | mpm record ID ROOT FILE... | mpm verify ID ROOT | mpm restore ID FILE REMOTE DEST [--ref GIT_REF]"}
}
