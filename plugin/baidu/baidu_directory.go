//go:build !no_baidu

package baidu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/waslesy/mpm/core"
	"net/url"
	"path"
	"strings"
	"time"
)

// The redirect URI must match the Baidu console exactly. Listen only on loopback.
func directoryLogin(x *core.Account, ctx context.Context, callback string, launch func(string) error) error {
	u, e := url.Parse(callback)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Port() == "0" || u.Path == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("RedirectURI must be http://127.0.0.1:PORT/callback")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	code, e := core.ReceiveCode(ctx, u.Host, u.Path, func(_, state string) string {
		args := url.Values{"client_id": {x.Client}, "state": {state}, "redirect_uri": {callback}, "show_dir": {"1"}}
		return "https://pan.baidu.com/union/oauth/authorize?" + args.Encode()
	}, launch)
	if e != nil {
		return e
	}
	return directoryToken(x, ctx, "code2token", map[string]string{"code": code, "redirect_uri": callback})
}
func directoryToken(x *core.Account, ctx context.Context, method string, params map[string]string) error {
	params["client_id"] = x.Client
	params["client_secret"] = x.Secret
	data, _ := json.Marshal(params)
	var token struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int64  `json:"expires_in"`
		Scope   string
		Paths   []string `json:"authorized_paths"`
	}
	if e := panRequest(ctx, "https://pan.baidu.com/xpan/oauth/"+method, nil, "application/json", bytes.NewReader(data), &token); e != nil {
		return e
	}
	if token.Access == "" || token.Refresh == "" || token.Expires <= 0 || len(token.Paths) == 0 {
		return errors.New("missing Baidu directory grant")
	}
	for _, p := range token.Paths {
		if !path.IsAbs(p) || path.Clean(p) != p || strings.ContainsAny(p, "\\\x00") {
			return errors.New("invalid Baidu authorized path")
		}
	}
	roots, _ := json.Marshal(token.Paths)
	x.Roots = string(roots)
	x.Scope = token.Scope
	x.Access = token.Access
	x.Refresh = token.Refresh
	x.Expires = time.Now().Unix() + token.Expires
	return nil
}
func (b pan) roots() []string {
	if b.x.Roots == "" {
		return []string{b.root()}
	}
	var roots []string
	json.Unmarshal([]byte(b.x.Roots), &roots)
	return roots
}
