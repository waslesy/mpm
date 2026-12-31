package main

import (
	"errors"
	"os"
	"path/filepath"
)

// Only upload metadata is persisted. The source file is never copied.
type uploadState struct {
	SHA, ID, Session string
	Remaining        []int
	Created, Size    int64
	Chunk            int64 `json:",omitempty"`
}

func uploadPath(keys ...string) (string, error) {
	dir, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	dir = filepath.Join(dir, configNamespace, "uploads")
	return filepath.Join(dir, sum(keys)+".uploading"), nil
}
func uploadLock(keys ...string) (string, *os.File, error) {
	p, e := uploadPath(keys...)
	if e != nil {
		return "", nil, e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return "", nil, e
	}
	lock, e := lockFile(p + ".lock")
	return p, lock, e
}
func readUpload(p, h string) (uploadState, error) {
	s, e := loadUpload(p)
	if os.IsNotExist(e) {
		return uploadState{SHA: h}, nil
	}
	if e != nil {
		return s, e
	}
	if s.SHA != h {
		return s, errors.New("source differs from pending upload; use a new destination")
	}
	return s, nil
}
func (s uploadState) save(p string) error      { return writeProtected(p, s, true) }
func loadUpload(p string) (uploadState, error) { return readProtected[uploadState](p) }
