//go:build !no_google

package google

import (
	"context"
	"errors"
	"github.com/waslesy/mpm/core"
	"google.golang.org/api/drive/v3"
	"net/http"
	"strings"
)

func driveObject(f *drive.File) core.CompareObject {
	return core.CompareObject{ID: f.Id, Name: f.Name, Size: f.Size, Dir: f.MimeType == folder, Revision: f.HeadRevisionId, SHA256: f.Sha256Checksum, Unsupported: strings.HasPrefix(f.MimeType, "application/vnd.google-apps.") && f.MimeType != folder}
}
func (c cloud) compareFS() core.CompareFS {
	return core.CompareFS{Provider: "google", Identity: c.identity,
		Stat: func(r core.Remote, _ bool) (core.CompareObject, error) {
			f, e := c.resolve(r)
			if e != nil {
				return core.CompareObject{}, e
			}
			if r.ID != "" && f.Id != r.ID {
				return core.CompareObject{}, errors.New("unexpected Google file ID")
			}
			return driveObject(f), nil
		},
		List: func(dir core.CompareObject) ([]core.CompareObject, error) {
			var files []core.CompareObject
			seen := map[string]bool{}
			token := ""
			for {
				page, e := c.page(dir.ID, "", token, 1000)
				if e != nil {
					return nil, e
				}
				for _, f := range page.Files {
					files = append(files, driveObject(f))
				}
				token = page.NextPageToken
				if token == "" {
					return files, nil
				}
				if seen[token] {
					return nil, errors.New("repeated Drive page token")
				}
				seen[token] = true
			}
		},
		Media: func(ctx context.Context, o core.CompareObject) (*http.Response, error) {
			resp, e := c.s.Files.Get(o.ID).Context(ctx).Download()
			if e != nil {
				return nil, apiErr(e)
			}
			return resp, nil
		},
	}
}
