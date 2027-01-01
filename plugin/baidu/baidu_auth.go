//go:build !no_baidu

package baidu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const panAPI = "https://pan.baidu.com/rest/2.0/xpan/"
const baiduOAuth = "https://openapi.baidu.com/oauth/2.0/"

type pan struct {
	ctx context.Context
	x   core.Account
}

// Never propagate raw HTTP errors: Baidu puts credentials in the query string.
type sizedBody struct {
	io.Reader
	size int64
}

type panAPIError int

func (e panAPIError) Error() string { return fmt.Sprintf("Baidu API error %d", int(e)) }

var errPanNetwork = errors.New("Baidu network interrupted")

func panRequest(ctx context.Context, endpoint string, q url.Values, contentType string, body io.Reader, out any) error {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, body)
	if e != nil {
		return errors.New("invalid Baidu endpoint")
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
		if sr, ok := body.(*sizedBody); ok {
			req.ContentLength = sr.size
		}
	}
	client := http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return errPanNetwork
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", errPanNetwork, resp.StatusCode)
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if e != nil {
		return errPanNetwork
	}
	var status *struct {
		Errno int
		Code  int `json:"error_code"`
		Error string
	}
	if json.Unmarshal(data, &status) != nil || status == nil {
		return fmt.Errorf("invalid Baidu response (HTTP %d)", resp.StatusCode)
	}
	switch status.Error {
	case "slow_down":
		return errSlow
	case "authorization_pending":
		return errPending
	case "":
	default:
		return errors.New("Baidu authorization failed; sign in again")
	}
	if status.Errno == 0 {
		status.Errno = status.Code
	}
	if status.Errno != 0 {
		return panAPIError(status.Errno)
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("Baidu HTTP %d", resp.StatusCode)
	}
	if json.Unmarshal(data, out) != nil {
		return errors.New("invalid Baidu response fields")
	}
	return nil
}

var errSlow = errors.New("Baidu requested slower polling")
var errPending = errors.New("Baidu authorization pending")

func (b pan) api(endpoint string, q, form url.Values, out any) error {
	access, tokenErr := core.SessionAccess(b.ctx, b.x)
	if tokenErr != nil {
		return tokenErr
	}
	q.Set("access_token", access)
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	return panRequest(b.ctx, endpoint, q, "application/x-www-form-urlencoded", body, out)
}
func exchangeBaidu(x *core.Account, ctx context.Context, grant, key, value string) error {
	var token struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int64  `json:"expires_in"`
	}
	q := url.Values{"client_id": {x.Client}, "client_secret": {x.Secret}, "grant_type": {grant}, key: {value}}
	if e := panRequest(ctx, baiduOAuth+"token", q, "", nil, &token); e != nil {
		return e
	}
	if token.Access == "" || token.Refresh == "" || token.Expires <= 0 {
		return errors.New("incomplete Baidu authorization")
	}
	x.Access, x.Refresh, x.Expires = token.Access, token.Refresh, time.Now().Unix()+token.Expires
	return nil
}
func loginBaidu(v core.Vault, ctx context.Context, a, file string, ro bool, launch func(string) error) (any, error) {
	if _, e := os.Lstat(v.Path(a)); !os.IsNotExist(e) {
		return nil, errors.New("alias already linked or unavailable")
	}
	var app struct{ AppName, AppKey, SecretKey, RedirectURI string }
	var data []byte
	var e error
	if file == "-" {
		data, e = io.ReadAll(io.LimitReader(os.Stdin, 65536))
	} else {
		data, e = os.ReadFile(file)
	}
	if e != nil || json.Unmarshal(data, &app) != nil || app.AppKey == "" || app.SecretKey == "" || app.AppName == "" || app.AppName == "." || app.AppName == ".." || strings.ContainsAny(app.AppName, "/\\\x00") {
		return nil, errors.New("use --client PATH with AppName, AppKey and SecretKey")
	}
	x := core.Account{Provider: "baidu", AppName: app.AppName, Client: app.AppKey, Secret: app.SecretKey, ReadOnly: ro}
	if app.RedirectURI != "" {
		e = directoryLogin(&x, ctx, app.RedirectURI, launch)
	} else {
		e = deviceLogin(&x, ctx, launch)
	}
	if e != nil {
		return nil, e
	}
	var user struct{ UK json.Number }
	if e = (pan{ctx, x}).api(panAPI+"nas", url.Values{"method": {"uinfo"}}, nil, &user); e != nil {
		return nil, e
	}
	if user.UK == "" || user.UK == "0" {
		return nil, errors.New("missing Baidu user identity")
	}
	x.Identity = user.UK.String()
	if e = v.Save(a, x); e != nil {
		return nil, e
	}
	return map[string]any{"account": a, "provider": "baidu", "readOnly": ro, "roots": (pan{ctx, x}).roots()}, nil
}
func baiduURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.User == nil && (strings.HasSuffix(u.Hostname(), ".baidu.com") || strings.HasSuffix(u.Hostname(), ".baidupcs.com"))
}

// Baidu refresh tokens are single use. Take a process lock and reload before rotation.
func openPan(v core.Vault, ctx context.Context, a string, x core.Account) (pan, error) {
	if x.Expires > time.Now().Unix()+60 {
		return pan{ctx, x}, nil
	}
	if x.Refresh == "" {
		return pan{}, errors.New("SSH authorization expired; retry the command")
	}
	lock, e := core.LockFile(v.Path(a) + ".lock")
	if e != nil {
		return pan{}, e
	}
	defer lock.Close()
	current, e := v.Load(a)
	if e != nil {
		return pan{}, e
	}
	if current.Provider != "baidu" || current.Identity != x.Identity || current.AppName != x.AppName || current.Client != x.Client || current.Roots != x.Roots || current.ReadOnly != x.ReadOnly {
		return pan{}, errors.New("account changed; retry")
	}
	if current.Expires <= time.Now().Unix()+60 {
		if current.Roots != "" {
			e = directoryToken(&current, ctx, "refreshtoken", map[string]string{"refresh_token": current.Refresh})
		} else {
			e = exchangeBaidu(&current, ctx, "refresh_token", "refresh_token", current.Refresh)
		}
		if e != nil {
			return pan{}, e
		}
		if e = v.Store(a, current, true); e != nil {
			return pan{}, e
		}
	}
	return pan{ctx, current}, nil
}

func deviceLogin(x *core.Account, ctx context.Context, launch func(string) error) error {
	var dev struct {
		Code     string `json:"device_code"`
		QR       string `json:"qrcode_url"`
		Expires  int    `json:"expires_in"`
		Interval int
	}
	q := url.Values{"response_type": {"device_code"}, "client_id": {x.Client}, "scope": {"basic,netdisk"}}
	if e := panRequest(ctx, baiduOAuth+"device/code", q, "", nil, &dev); e != nil {
		return e
	}
	if dev.Code == "" || dev.Expires <= 0 || !baiduURL(dev.QR) || launch(dev.QR) != nil {
		return errors.New("cannot open Baidu QR authorization")
	}
	fmt.Fprintln(os.Stderr, "请在浏览器扫码授权百度网盘。")
	ctx, cancel := context.WithTimeout(ctx, time.Duration(dev.Expires)*time.Second)
	defer cancel()
	for {
		if e := core.WaitRetry(ctx, time.Duration(max(5, dev.Interval))*time.Second); e != nil {
			return errors.New("Baidu login expired")
		}
		switch e := exchangeBaidu(x, ctx, "device_token", "code", dev.Code); e {
		case errSlow:
			dev.Interval = max(5, dev.Interval) + 5
		case errPending:
		default:
			return e
		}
	}
}
