package core

import (
	"errors"
	"regexp"
	"strings"
)

type Quota struct {
	Provider                          string
	Account                           string
	LimitBytes, FreeBytes             *int64
	UsedBytes, DriveBytes, TrashBytes int64
	Aliases                           []string
}

var fileID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type Remote struct {
	Account, ID string
	Parts       []string
	Dir         bool
}

func ParseRemote(arg string) (Remote, bool, error) {
	var r Remote
	a, path, ok := strings.Cut(arg, ":")
	if !ok || len(a) == 1 || strings.ContainsAny(a, "/\\") {
		return r, false, nil
	}
	key, e := Alias(a)
	if e != nil {
		return r, true, e
	}
	r.Account = key
	if strings.HasPrefix(path, "id:") && fileID.MatchString(path[3:]) {
		r.ID = path[3:]
		return r, true, nil
	}
	if !strings.HasPrefix(path, "/") {
		return r, true, errors.New("expected alias:/path or alias:id:FILE_ID")
	}
	r.Dir = strings.HasSuffix(path, "/")
	if path != "/" {
		r.Parts = strings.Split(strings.TrimSuffix(path[1:], "/"), "/")
		for _, p := range r.Parts {
			if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\\x00") {
				return r, true, errors.New("invalid remote path")
			}
		}
	}
	return r, true, nil
}
