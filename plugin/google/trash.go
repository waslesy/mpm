//go:build !no_google

package google

import (
	"context"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"time"

	"google.golang.org/api/drive/v3"
)

func googleTrash(ctx context.Context, x core.Account, name string, commit bool) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	s, e := googleService(x, ctx)
	if e != nil {
		return nil, e
	}
	return driveTrash(ctx, s, name, x.Identity, commit)
}
func driveTrash(ctx context.Context, s *drive.Service, name, identity string, commit bool) (any, error) {
	about, e := s.About.Get().Fields("user(permissionId),storageQuota(usageInDriveTrash)").Context(ctx).Do()
	if e != nil {
		return nil, apiErr(e)
	}
	if about.User == nil || about.User.PermissionId == "" || about.User.PermissionId != identity || about.StorageQuota == nil {
		return nil, errors.New("cannot confirm Google account or trash quota")
	}
	result := map[string]any{"account": name, "provider": "google", "preview": !commit, "trashBytesBefore": about.StorageQuota.UsageInDriveTrash, "scope": "all trash in this personal Drive, including non-Kiln files"}
	if !commit {
		result["warning"] = "Permanent deletion. Confirm only if you intend to empty the entire account trash."
		return result, nil
	}
	if e = s.Files.EmptyTrash().Context(ctx).Do(); e != nil {
		return nil, fmt.Errorf("empty-trash unconfirmed; check Drive before retrying: %w", apiErr(e))
	}
	result["emptied"] = true
	return result, nil
}

// Move one owned file to trash by ID. Never use EmptyTrash or permanent Delete.
func (c cloud) removeOne(req core.FileRequest) (any, error) {
	f, err := c.resolve(req.Remote)
	if err != nil {
		return nil, err
	}
	if f.MimeType == folder || f.MimeType == "" || f.Trashed {
		return nil, errors.New("expected an active Drive file")
	}
	out, err := req.Removal(f.Id, f.Size, "trash")
	if err != nil || len(req.Args) == 2 {
		return out, err
	}
	before, err := c.s.Files.Get(f.Id).Fields("id,name,ownedByMe,trashed,mimeType").Context(c.ctx).Do()
	if err != nil {
		return nil, apiErr(err)
	}
	if !before.OwnedByMe || before.Id != f.Id || before.Name != f.Name || before.Trashed || before.MimeType != f.MimeType {
		return nil, errors.New("Drive file changed or not owned by this account")
	}
	_, err = c.s.Files.Update(f.Id, &drive.File{Trashed: true}).Fields("id,trashed").Context(c.ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("trash unconfirmed; check ID before retrying: %w", apiErr(err))
	}
	after, err := c.s.Files.Get(f.Id).Fields("id,trashed").Context(c.ctx).Do()
	if err != nil || after.Id != f.Id || !after.Trashed {
		return nil, errors.New("Drive trash not confirmed by readback; check ID")
	}
	out["trashed"] = true
	return out, nil
}
