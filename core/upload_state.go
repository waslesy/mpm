package core

import (
	"errors"
	"os"
	"path/filepath"
)

// Only upload metadata is persisted. The source file is never copied.
type UploadState struct {
	SHA, ID, Session string
	Remaining        []int
	Created, Size    int64
	Chunk            int64 `json:",omitempty"`
}

func UploadPath(keys ...string) (string, error) {
	dir, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	dir = filepath.Join(dir, ConfigNamespace, "uploads")
	return filepath.Join(dir, sum(keys)+".uploading"), nil
}
func UploadLock(keys ...string) (string, *os.File, error) {
	p, e := UploadPath(keys...)
	if e != nil {
		return "", nil, e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return "", nil, e
	}
	lock, e := LockFile(p + ".lock")
	return p, lock, e
}
func ReadUpload(p, h string) (UploadState, error) {
	s, e := LoadUpload(p)
	if os.IsNotExist(e) {
		return UploadState{SHA: h}, nil
	}
	if e != nil {
		return s, e
	}
	if s.SHA != h {
		return s, errors.New("source differs from pending upload; use a new destination")
	}
	return s, nil
}
func (s UploadState) Save(p string) error      { return writeProtected(p, s, true) }
func LoadUpload(p string) (UploadState, error) { return readProtected[UploadState](p) }
