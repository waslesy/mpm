package main

import (
	"errors"
	"regexp"
	"strings"
)

type quota struct {
	Provider                          string
	Account                           string
	LimitBytes, FreeBytes             *int64
	UsedBytes, DriveBytes, TrashBytes int64
	Aliases                           []string
}

var fileID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type remote struct {
	account, id string
	parts       []string
	dir         bool
}

func parseRemote(arg string) (remote, bool, error) {
	var r remote
	a, path, ok := strings.Cut(arg, ":")
	if !ok || len(a) == 1 || strings.ContainsAny(a, "/\\") {
		return r, false, nil
	}
	key, e := alias(a)
	if e != nil {
		return r, true, e
	}
	r.account = key
	if strings.HasPrefix(path, "id:") && fileID.MatchString(path[3:]) {
		r.id = path[3:]
		return r, true, nil
	}
	if !strings.HasPrefix(path, "/") {
		return r, true, errors.New("expected alias:/path or alias:id:FILE_ID")
	}
	r.dir = strings.HasSuffix(path, "/")
	if path != "/" {
		r.parts = strings.Split(strings.TrimSuffix(path[1:], "/"), "/")
		for _, p := range r.parts {
			if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\\x00") {
				return r, true, errors.New("invalid remote path")
			}
		}
	}
	return r, true, nil
}
