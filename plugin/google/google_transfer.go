//go:build !no_google

package google

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

func verify(a string, f *drive.File, size int64, h string) (core.Receipt, error) {
	if f.Id == "" || f.Size != size || !strings.EqualFold(f.Sha256Checksum, h) {
		return core.Receipt{}, fmt.Errorf("Drive ID %s: missing or mismatched SHA-256/size", f.Id)
	}
	return core.Receipt{Account: a, ID: f.Id, Name: f.Name, SHA256: h, Bytes: size}, nil
}
func (c cloud) upload(src string, r core.Remote) (core.Receipt, error) {
	var zero core.Receipt
	f, size, e := core.UploadSource(src)
	if e != nil {
		return zero, e
	}
	defer f.Close()
	name := filepath.Base(src)
	if !r.Dir && r.ID == "" {
		name = r.Parts[len(r.Parts)-1]
		r.Parts = r.Parts[:len(r.Parts)-1]
	}
	resume := size >= driveChunk && c.client != nil
	meta, e := c.newChild(r, name, resume)
	if e != nil {
		return zero, e
	}
	if resume {
		return c.resumeUpload(f, size, meta, r.Account)
	}
	h := sha256.New()
	body := io.TeeReader(f, h)

	out, e := c.s.Files.Create(meta).Media(body, googleapi.ContentType("application/octet-stream"), googleapi.ChunkSize(8<<20), googleapi.ChunkRetryDeadline(2*time.Minute), googleapi.ChunkTransferTimeout(5*time.Minute)).Fields(fields).Context(c.ctx).Do()
	if e != nil {
		return zero, fmt.Errorf("upload unconfirmed; check destination before retry: %w", apiErr(e))
	}
	return verify(r.Account, out, size, fmt.Sprintf("%x", h.Sum(nil)))
}
func (c cloud) download(r core.Remote, dst string) (core.Receipt, error) {
	return c.downloadAs(r, dst, r.Account, "")
}
func (c cloud) downloadAs(r core.Remote, dst, identity, expected string) (core.Receipt, error) {
	var zero core.Receipt
	f, e := c.resolve(r)
	if e != nil {
		return zero, e
	}
	if f.MimeType == folder || f.Sha256Checksum == "" {
		return zero, errors.New("expected a binary Drive file with SHA-256; native docs and shortcuts require export or resolution")
	}
	if expected != "" && !strings.EqualFold(f.Sha256Checksum, expected) {
		return zero, errors.New("Drive SHA-256 differs from expected digest")
	}
	dst, e = core.TargetPath(dst, f.Name)
	if e != nil {
		return zero, e
	}
	meta := core.DownloadFile{ID: f.Id, Name: f.Name, Size: f.Size, SHA256: f.Sha256Checksum, Revision: f.HeadRevisionId}
	return core.Receive(c.ctx, r.Account, identity, dst, meta, func(ctx context.Context, offset int64) (*http.Response, error) {
		call := c.s.Files.Get(f.Id).Context(ctx)
		if offset > 0 {
			call.Header().Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		response, e := call.Download()
		if e != nil {
			return nil, fmt.Errorf("download: %w", apiErr(e))
		}
		return response, nil
	})
}

func (c cloud) newChild(r core.Remote, name string, resume bool) (*drive.File, error) {
	parent, e := c.resolve(r)
	if e != nil {
		return nil, e
	}
	if parent.MimeType != folder {
		return nil, errors.New("destination parent must be a folder")
	}
	meta := &drive.File{Name: name, Parents: []string{parent.Id}}
	// Resumable uploads reconcile existing objects by ID under their session lock.
	if resume {
		return meta, nil
	}
	existing, e := c.find(parent.Id, name)
	if e != nil {
		return nil, e
	}
	if existing != nil {
		return nil, fmt.Errorf("destination exists, ID %s; choose a new name", existing.Id)
	}
	return meta, nil
}
func (c cloud) mkdir(r core.Remote) (*drive.File, error) {
	n := len(r.Parts)
	if n == 0 {
		return nil, errors.New("mkdir requires a new folder path")
	}
	name := r.Parts[n-1]
	r.Parts = r.Parts[:n-1]
	r.Dir = true
	meta, e := c.newChild(r, name, false)
	if e != nil {
		return nil, e
	}
	meta.MimeType = folder
	out, e := c.s.Files.Create(meta).Fields(fields).Context(c.ctx).Do()
	if e != nil {
		return nil, fmt.Errorf("mkdir unconfirmed; check parent: %w", apiErr(e))
	}
	return out, nil
}
