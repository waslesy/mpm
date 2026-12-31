package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Keep a private pointer to a random sibling, not a predictable user file.
// The file length is the checkpoint; a killed process releases its OS lock.
func openPartial(dst, identity string, f downloadFile) (*os.File, func(bool), error) {
	dir := filepath.Dir(dst)
	if !resumableDownload(f) {
		tmp, e := os.CreateTemp(dir, ".kiln-part-*.downloading")
		return tmp, func(bool) { os.Remove(tmp.Name()) }, e
	}
	abs, e := filepath.Abs(dst)
	if e != nil {
		return nil, nil, e
	}
	cfg, e := os.UserConfigDir()
	if e != nil {
		return nil, nil, e
	}
	state := filepath.Join(cfg, configNamespace, "downloads")
	if e = os.MkdirAll(state, 0700); e != nil {
		return nil, nil, e
	}
	key := filepath.Join(state, sum([]any{identity, f.ID, f.Revision, f.Size, f.SHA256, abs}))
	lock, e := lockFile(key + ".lock")
	if e != nil {
		return nil, nil, e
	}
	tmp, e := reopenPart(dir, key)
	if e != nil {
		lock.Close()
		return nil, nil, e
	}
	return tmp, func(done bool) {
		defer lock.Close()
		if done {
			os.Remove(key)
			os.Remove(tmp.Name())
		}
	}, nil
}

type partRef struct {
	Name string
	ID   [2]uint64
}

func reopenPart(dir, key string) (*os.File, error) {
	data, e := os.ReadFile(key)
	if e == nil {
		var ref partRef
		if json.Unmarshal(data, &ref) != nil || filepath.Base(ref.Name) != ref.Name || !strings.HasPrefix(ref.Name, ".kiln-part-") {
			return nil, errors.New("invalid download checkpoint")
		}
		p := filepath.Join(dir, ref.Name)
		info, err := os.Lstat(p)
		if err == nil {
			if !info.Mode().IsRegular() {
				return nil, errors.New("invalid partial file")
			}
			tmp, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				return nil, err
			}
			id, err := handleID(tmp, true)
			if err != nil || id != ref.ID {
				tmp.Close()
				return nil, errors.New("partial file replaced or linked")
			}
			return tmp, nil
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		if e = os.Remove(key); e != nil {
			return nil, e
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	tmp, e := os.CreateTemp(dir, ".kiln-part-*.downloading")
	if e != nil {
		return nil, e
	}
	id, e := handleID(tmp, true)
	if e == nil {
		data, _ = json.Marshal(partRef{filepath.Base(tmp.Name()), id})
		e = publish(key, data)
	}
	if e != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, e
	}
	return tmp, nil
}

func resumableDownload(f downloadFile) bool {
	return f.Size >= 8<<20 && (f.SHA256 != "" || f.Revision != "")
}
