//go:build !no_google

package google

import (
	"context"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/desktop"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
	"net/http"
	"os"
	"time"
)

func config(x core.Account) *oauth2.Config {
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
func open(v core.Vault, ctx context.Context, a string) (*drive.Service, error) {
	x, e := v.Load(a)
	if e != nil {
		return nil, e
	}
	return googleService(x, ctx)
}
func googleService(x core.Account, ctx context.Context) (*drive.Service, error) {
	if x.Provider != "" {
		return nil, errors.New("not a Google account")
	}
	return service(ctx, googleClient(x, ctx))
}
func googleClient(x core.Account, ctx context.Context) *http.Client {
	if x.Refresh == "" && x.Access != "" {
		return oauth2.NewClient(googleNetwork(ctx), core.SessionTokens(ctx, x))
	}
	return config(x).Client(googleNetwork(ctx), &oauth2.Token{RefreshToken: x.Refresh})
}

func googleLease(ctx context.Context, _ core.Vault, x core.Account, _ string) (string, int64, error) {
	t, e := config(x).TokenSource(googleNetwork(ctx), &oauth2.Token{RefreshToken: x.Refresh}).Token()
	if e != nil {
		return "", 0, errors.New("Google authorization failed")
	}
	return t.AccessToken, t.Expiry.Unix(), nil
}

func authorize(ctx context.Context, c *oauth2.Config, launch func(string) error) (*oauth2.Token, error) {
	verifier := oauth2.GenerateVerifier()
	code, e := core.ReceiveCode(ctx, "127.0.0.1:0", "/callback", func(host, state string) string {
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
func loginClient(v core.Vault, file string) (core.Account, error) {
	if file == "" {
		file = os.Getenv(core.GoogleClientEnv)
	}
	if file == "" && core.BundledID != "" {
		return core.Account{Client: core.BundledID, Secret: core.BundledSecret}, nil
	}
	if file == "" {
		names, e := v.Names()
		if e != nil {
			return core.Account{}, e
		}
		var client core.Account
		for _, name := range names {
			x, e := v.Load(name)
			if e != nil {
				return core.Account{}, fmt.Errorf("cannot load %s, specify --client explicitly: %w", name, e)
			}
			if x.Provider != "" {
				continue
			}
			if client.Client != "" && (x.Client != client.Client || x.Secret != client.Secret) {
				return core.Account{}, errors.New("multiple desktop clients: specify --client PATH")
			}
			client = core.Account{Client: x.Client, Secret: x.Secret}
		}
		if client.Client == "" {
			return core.Account{}, noDesktopClient
		}
		return client, nil
	}
	app, e := desktop.Load(file)
	if e != nil {
		return core.Account{}, e
	}
	return core.Account{Client: app.ID, Secret: app.Secret}, nil
}
func login(v core.Vault, ctx context.Context, a string, ro bool, file string) (any, error) {
	if _, e := os.Lstat(v.Path(a)); e == nil {
		return nil, errors.New("alias already linked; choose another or unlink first")
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	x, e := loginClient(v, file)
	if e != nil {
		return nil, e
	}
	x.ReadOnly = ro
	c := config(x)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ctx = googleNetwork(ctx)
	tok, e := authorize(ctx, c, core.Browser)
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
	if e = v.Save(a, x); e != nil {
		return nil, e
	}
	return map[string]any{"account": a, "readOnly": ro}, nil
}
