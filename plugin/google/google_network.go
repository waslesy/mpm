package google

import (
	"context"
	"golang.org/x/oauth2"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Only use a configured local VPN listener. Explicit proxy policy wins.
func localProxy(server string) *url.URL {
	if strings.Contains(server, "=") {
		for _, s := range strings.Split(server, ";") {
			key, v, ok := strings.Cut(strings.TrimSpace(s), "=")
			if ok && strings.EqualFold(key, "https") {
				server = v
				break
			}
		}
	}
	if !strings.Contains(server, "://") {
		server = "http://" + server
	}
	u, e := url.Parse(server)
	if e != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" {
		return nil
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return nil
	}
	n, e := strconv.ParseUint(u.Port(), 10, 16)
	if e != nil || n == 0 {
		return nil
	}
	return u
}
func explicitProxy() bool {
	return os.Getenv("HTTPS_PROXY") != "" || os.Getenv("https_proxy") != "" || os.Getenv("NO_PROXY") != "" || os.Getenv("no_proxy") != ""
}
func googleNetwork(ctx context.Context) context.Context {
	if ctx.Value(oauth2.HTTPClient) != nil || explicitProxy() {
		return ctx
	}
	tr, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return ctx
	}
	tr = tr.Clone()
	tr.Proxy = func(r *http.Request) (*url.URL, error) {
		if r.URL.Scheme == "https" && strings.HasSuffix(r.URL.Hostname(), ".googleapis.com") {
			return localProxy(systemProxy()), nil
		}
		return http.ProxyFromEnvironment(r)
	}
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: tr})
}
