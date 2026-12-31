package core

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/oauth2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var aliasRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{1,63}$`)

func Alias(s string) (string, error) {
	if !aliasRE.MatchString(s) || strings.HasSuffix(s, ".") || !filepath.IsLocal(s) {
		return "", errors.New("use a 2-64 character storage alias (ASCII letters, digits, . _ -)")
	}
	return strings.ToLower(s), nil
}

type Account struct {
	Provider, AppName, Access, Roots, Scope string
	Expires                                 int64
	Client, Secret, Refresh, Identity       string
	ReadOnly                                bool
}

func (x Account) valid() bool { return x.Refresh != "" && x.Identity != "" && x.Client != "" }

type Vault string

func (v Vault) Path(a string) string { return filepath.Join(string(v), a+".oauth") }
func (v Vault) Names() ([]string, error) {
	names := []string{}
	items, e := os.ReadDir(string(v))
	if os.IsNotExist(e) {
		return names, nil
	}
	if e != nil {
		return nil, e
	}
	for _, f := range items {
		if f.Type().IsRegular() && strings.HasSuffix(f.Name(), ".oauth") {
			name := strings.TrimSuffix(f.Name(), ".oauth")
			k, e := Alias(name)
			if e != nil || name != k {
				return nil, errors.New("unexpected storage alias on disk")
			}
			names = append(names, k)
		}
	}
	return names, nil
}
func (v Vault) Load(a string) (Account, error) {
	x, e := readProtected[Account](v.Path(a))
	if os.IsNotExist(e) {
		return x, fmt.Errorf("unknown account %s", a)
	}
	if e != nil {
		return Account{}, e
	}
	if !x.valid() {
		return Account{}, errors.New("invalid or unreadable saved account")
	}
	return x, nil
}
func (v Vault) Save(a string, x Account) error { return v.Store(a, x, false) }
func (v Vault) Store(a string, x Account, replace bool) error {
	if e := os.MkdirAll(string(v), 0700); e != nil {
		return e
	}
	return writeProtected(v.Path(a), x, replace)
}

// Both providers use a loopback callback. Only their URL and token exchange differ.
func ReceiveCode(ctx context.Context, addr, path string, authURL func(host, state string) string, launch func(string) error) (string, error) {
	ln, e := net.Listen("tcp4", addr)
	if e != nil {
		return "", e
	}
	defer ln.Close()
	state := oauth2.GenerateVerifier()
	codes := make(chan string, 1)
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != path || q.Get("state") != state {
			http.Error(w, "Invalid callback", 400)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		fmt.Fprintln(w, "Kiln 已收到授权回调。可以关闭此页，回到终端查看连接结果。")
		select {
		case codes <- q.Get("code"):
		default:
		}
	})}
	defer server.Close()
	go server.Serve(ln)
	// A browser launcher can remain attached until the browser closes.
	target := authURL(ln.Addr().String(), state)
	failed := make(chan struct{})
	go func() {
		if launch(target) != nil {
			close(failed)
		}
	}()
	select {
	case <-failed:
		return "", errors.New("could not open authorization page")
	case <-ctx.Done():
		return "", ctx.Err()
	case code := <-codes:
		if code == "" {
			return "", errors.New("authorization declined or incomplete")
		}
		return code, nil
	}
}
