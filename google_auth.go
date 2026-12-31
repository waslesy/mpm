//go:build !no_google

package main

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
	"github.com/waslesy/mpm/internal/desktop"
	"net/http"
	"os"
	"time"
)

func (x account) config() *oauth2.Config {
	scope := drive.DriveScope
	if x.ReadOnly {
		scope = drive.DriveReadonlyScope
	}
	return &oauth2.Config{ClientID: x.Client, ClientSecret: x.Secret, Endpoint: google.Endpoint, Scopes: []string{scope}}
}
func service(ctx context.Context, c *http.Client) (*drive.Service, error) {
	if c.Transport != nil {
		c.Transport = driveTransport{c.Transport}
	}
	return drive.NewService(ctx, option.WithHTTPClient(c))
}
func (v vault) open(ctx context.Context, a string) (*drive.Service, error) {
	x, e := v.load(a)
	if e != nil {
		return nil, e
	}
	return x.google(ctx)
}
func (x account) google(ctx context.Context) (*drive.Service, error) {
	if x.Provider != "" {
		return nil, errors.New("not a Google account")
	}
	return service(ctx, x.googleClient(ctx))
}
func (x account) googleClient(ctx context.Context) *http.Client {
	return x.config().Client(googleNetwork(ctx), &oauth2.Token{RefreshToken: x.Refresh})
}

func authorize(ctx context.Context, c *oauth2.Config, launch func(string) error) (*oauth2.Token, error) {
	verifier := oauth2.GenerateVerifier()
	code, e := receiveCode(ctx, "127.0.0.1:0", "/callback", func(host, state string) string {
		c.RedirectURL = "http://" + host + "/callback"
		return c.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("prompt", "select_account consent"))
	}, launch)
	if e != nil {
		return nil, e
	}
	t, e := c.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if e != nil || t.RefreshToken == "" {
		return nil, errors.New("Google authorization failed or missing offline grant")
	}
	return t, nil
}

// Reuse only the desktop client. Consent, scope and refresh tokens belong to one account.
func (v vault) loginClient(file string) (account, error) {
	if file == "" {
		file = os.Getenv(googleClientEnv)
	}
	if file == "" && bundledID != "" {
		return account{Client: bundledID, Secret: bundledSecret}, nil
	}
	if file == "" {
		names, e := v.names()
		if e != nil {
			return account{}, e
		}
		var client account
		for _, name := range names {
			x, e := v.load(name)
			if e != nil {
				return account{}, fmt.Errorf("cannot load %s, specify --client explicitly: %w", name, e)
			}
			if x.Provider != "" {
				continue
			}
			if client.Client != "" && (x.Client != client.Client || x.Secret != client.Secret) {
				return account{}, errors.New("multiple desktop clients: specify --client PATH")
			}
			client = account{Client: x.Client, Secret: x.Secret}
		}
		if client.Client == "" {
			return account{}, noDesktopClient
		}
		return client, nil
	}
	app, e := desktop.Load(file)
	if e != nil {
		return account{}, e
	}
	return account{Client: app.ID, Secret: app.Secret}, nil
}
func (v vault) login(ctx context.Context, a string, ro bool, file string) (any, error) {
	if _, e := os.Lstat(v.path(a)); e == nil {
		return nil, errors.New("alias already linked; choose another or unlink first")
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	x, e := v.loginClient(file)
	if e != nil {
		return nil, e
	}
	x.ReadOnly = ro
	c := x.config()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ctx = googleNetwork(ctx)
	tok, e := authorize(ctx, c, browser)
	if e != nil {
		return nil, e
	}
	s, e := service(ctx, c.Client(ctx, tok))
	if e != nil {
		return nil, e
	}
	info, e := s.About.Get().Fields("user(permissionId)").Context(ctx).Do()
	if e != nil {
		return nil, apiErr(e)
	}
	if info.User == nil || info.User.PermissionId == "" {
		return nil, errors.New("Google did not return account identity")
	}
	x.Identity = info.User.PermissionId
	x.Refresh = tok.RefreshToken
	if e = v.save(a, x); e != nil {
		return nil, e
	}
	return map[string]any{"account": a, "readOnly": ro}, nil
}
