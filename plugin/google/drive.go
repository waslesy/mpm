//go:build !no_google

package google

import (
	"context"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"golang.org/x/oauth2"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func apiErr(e error) error {
	var g *googleapi.Error
	var n net.Error
	var auth *oauth2.RetrieveError
	var dns *net.DNSError
	switch {
	case errors.As(e, &auth):
		if auth.ErrorCode == "invalid_grant" {
			return errors.New("Google OAuth grant expired or revoked; reauthorize this account")
		}
		return errors.New("Google OAuth token exchange failed; check client and authorization")
	case errors.As(e, &g):
		switch g.Code {
		case 401:
			return errors.New("Drive HTTP 401: authorization rejected")
		case 404:
			return errors.New("Drive HTTP 404: item or upload session not found or inaccessible")
		case 429:
			return errors.New("Drive HTTP 429: rate limited")
		}
		if g.Code >= 500 {
			return fmt.Errorf("Drive HTTP %d: upstream service error", g.Code)
		}
		return fmt.Errorf("Drive HTTP %d: check permissions, quota and file ID", g.Code)
	case errors.Is(e, context.Canceled):
		return context.Canceled
	case errors.As(e, &dns):
		return errors.New("Drive DNS lookup failed")
	case errors.Is(e, io.EOF), errors.Is(e, io.ErrUnexpectedEOF):
		return errors.New("Drive connection closed early (EOF)")
	case errors.Is(e, syscall.ECONNRESET) || errors.Is(e, syscall.ECONNABORTED):
		return errors.New("Drive connection reset")
	case winsockTransient(e):
		return fmt.Errorf("Drive connection interrupted (Winsock %d)", socketCode(e))
	case errors.As(e, &n) && n.Timeout():
		return errors.New("Drive timeout")
	default:
		for errors.Unwrap(e) != nil {
			e = errors.Unwrap(e)
		}
		var code syscall.Errno
		if errors.As(e, &code) {
			return fmt.Errorf("Drive network OS error %d", code)
		}
		return fmt.Errorf("Drive request failed (%T); check network and Google authorization", e)
	}
}

func storage(ctx context.Context, names []string, open func(context.Context, string) (*drive.Service, error)) ([]core.Quota, error) {
	result := []core.Quota{}
	seen := map[string]int{}
	for _, a := range names {
		s, e := open(ctx, a)
		if e != nil {
			return nil, e
		}
		short, cancel := context.WithTimeout(ctx, time.Minute)
		b, e := s.About.Get().Fields("storageQuota,user(permissionId)").Context(short).Do()
		cancel()
		if e != nil {
			return nil, fmt.Errorf("%s: %w", a, apiErr(e))
		}
		if b.User == nil || b.User.PermissionId == "" || b.StorageQuota == nil {
			return nil, fmt.Errorf("%s: incomplete account data", a)
		}
		id := b.User.PermissionId
		if i, ok := seen[id]; ok {
			result[i].Aliases = append(result[i].Aliases, a)
			continue
		}
		q := b.StorageQuota
		row := core.Quota{Provider: "google", Account: a, UsedBytes: q.Usage, DriveBytes: q.UsageInDrive, TrashBytes: q.UsageInDriveTrash, Aliases: []string{a}}
		if q.Limit > 0 {
			free := max(q.Limit-q.Usage, 0)
			row.FreeBytes = &free
			row.LimitBytes = &q.Limit
		}
		seen[id] = len(result)
		result = append(result, row)
	}
	return result, nil
}

const folder = "application/vnd.google-apps.folder"
const fields = "id,name,mimeType,size,sha256Checksum,headRevisionId,modifiedTime,trashed"

type cloud struct {
	client   *http.Client
	identity string
	ctx      context.Context
	s        *drive.Service
}

func quote(s string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(s) + "'"
}
func (c cloud) page(parent, name, token string, n int64) (*drive.FileList, error) {
	q := quote(parent) + " in parents and trashed = false"
	if name != "" {
		q += " and name = " + quote(name)
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	defer cancel()
	b, e := c.s.Files.List().Spaces("drive").Q(q).PageSize(n).PageToken(token).Fields("nextPageToken,incompleteSearch,files(" + fields + ")").Context(ctx).Do()
	if e != nil {
		return nil, fmt.Errorf("list: %w", apiErr(e))
	}
	if b.IncompleteSearch {
		return nil, errors.New("Drive returned incomplete results")
	}
	return b, nil
}
func (c cloud) find(parent, name string) (*drive.File, error) {
	var hit *drive.File
	seen := map[string]bool{}
	token := ""
	for {
		b, e := c.page(parent, name, token, 100)
		if e != nil {
			return nil, e
		}
		for _, f := range b.Files {
			if f.Name != name {
				continue
			}
			if hit != nil {
				return nil, fmt.Errorf("ambiguous %q: IDs %s and %s; use alias:id:FILE_ID", name, hit.Id, f.Id)
			}
			hit = f
		}
		if b.NextPageToken == "" {
			return hit, nil
		}
		if seen[b.NextPageToken] {
			return nil, errors.New("repeated Drive page token")
		}
		token = b.NextPageToken
		seen[token] = true
	}
}
func (c cloud) resolve(r core.Remote) (*drive.File, error) {
	if r.ID != "" {
		f, e := c.s.Files.Get(r.ID).Fields(fields).Context(c.ctx).Do()
		if e != nil {
			return nil, fmt.Errorf("stat: %w", apiErr(e))
		}
		if f.Trashed {
			return nil, errors.New("file in trash")
		}
		return f, nil
	}
	f := &drive.File{Id: "root", Name: "/", MimeType: folder}
	for _, part := range r.Parts {
		if f.MimeType != folder {
			return nil, fmt.Errorf("%q is not a folder", f.Name)
		}
		var e error
		f, e = c.find(f.Id, part)
		if e != nil {
			return nil, e
		}
		if f == nil {
			return nil, fmt.Errorf("Drive item not found: %q", part)
		}
	}
	if r.Dir && f.MimeType != folder {
		return nil, errors.New("expected Drive folder")
	}
	return f, nil
}

// Only replay bodyless reads before returning headers. Never replay a create.
type driveTransport struct{ base http.RoundTripper }

func (t driveTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	for i := 0; ; i++ {
		resp, e := t.base.RoundTrip(r)
		if r.Method != "GET" || r.Body != nil || i >= 2 || r.Context().Err() != nil {
			return resp, e
		}
		var n net.Error
		transient := winsockTransient(e) || errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, syscall.ECONNRESET) || errors.Is(e, syscall.ECONNABORTED) || (errors.As(e, &n) && n.Timeout())
		if resp != nil {
			transient = resp.StatusCode >= 500 && resp.StatusCode <= 504 && resp.Header.Get("Retry-After") == ""
		}
		if !transient {
			return resp, e
		}
		if resp != nil {
			resp.Body.Close()
		}
		if err := core.WaitRetry(r.Context(), time.Second<<i); err != nil {
			return nil, err
		}
	}
}

func socketCode(e error) syscall.Errno { var code syscall.Errno; errors.As(e, &code); return code }
func winsockTransient(e error) bool {
	if runtime.GOOS == "windows" {
		switch socketCode(e) {
		case 10053, 10054, 10060:
			return true
		}
	}
	return false
}
