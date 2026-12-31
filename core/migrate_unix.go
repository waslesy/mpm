//go:build !windows

package core

import (
	"bytes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Offline, explicit operation only. No automatic plaintext fallback on normal reads.
func migrateVault(v Vault) (any, error) {
	box, err := recordCipher()
	if err != nil {
		return nil, err
	}
	var pending []string
	for _, loc := range []struct{ dir, ext string }{{string(v), ".oauth"}, {filepath.Join(filepath.Dir(string(v)), "uploads"), ".uploading"}} {
		files, err := os.ReadDir(loc.dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), loc.ext) {
				continue
			}
			if !f.Type().IsRegular() {
				return nil, errors.New("unexpected non-regular vault entry")
			}
			path := filepath.Join(loc.dir, f.Name())
			b, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			if bytes.HasPrefix(b, []byte(recordMagic)) {
				// Check every existing record before migrating any with a possibly wrong key.
				if _, err = cryptRecord(box, path, b, true); err != nil {
					return nil, err
				}
			} else {
				pending = append(pending, path)
			}
		}
	}
	for i, path := range pending {
		if err := migrateRecord(box, path); err != nil {
			return nil, fmt.Errorf("migration stopped after %d records: %w", i, err)
		}
	}
	return map[string]int{"migrated": len(pending)}, nil
}

func migrateRecord(box cipher.AEAD, path string) error {
	lock, err := LockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if filepath.Ext(path) == ".oauth" {
		var x Account
		if json.Unmarshal(b, &x) != nil || !x.valid() {
			return errors.New("invalid legacy account")
		}
	} else {
		// A Baidu retry can legitimately reset the checkpoint to just its SHA.
		var x UploadState
		if json.Unmarshal(b, &x) != nil || x.SHA == "" {
			return errors.New("invalid legacy upload")
		}
	}
	out, err := cryptRecord(box, path, b, false)
	if err != nil {
		return err
	}
	return writeAtomic(path, out, true)
}
