package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Publish a complete immutable record. Concurrent publishers cannot replace it.
func publish(path string, data []byte) error { return writeAtomic(path, data, false) }
func writeAtomic(path string, data []byte, replace bool) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".pending-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	if err := errors.Join(e, f.Close()); err != nil {
		return err
	}
	if replace {
		return os.Rename(f.Name(), path)
	}
	return os.Link(f.Name(), path)
}

// Credentials and upload receipts share the platform protection and atomic file format.
func writeProtected(path string, v any, replace bool) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	b, e = protect(path, b, false)
	if e != nil {
		return e
	}
	return writeAtomic(path, b, replace)
}
func readProtected[T any](path string) (T, error) {
	var v T
	b, e := os.ReadFile(path)
	if e != nil {
		return v, e
	}
	b, e = protect(path, b, true)
	if e != nil {
		return v, e
	}
	if json.Unmarshal(b, &v) != nil {
		return v, errors.New("invalid protected record")
	}
	return v, nil
}
