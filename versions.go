package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

type versionLock struct {
	Manifest Manifest `json:"manifest"`
	SHA      string   `json:"sha256"`
}

func versionCommand(op string, args []string) (any, error) {
	if len(args) < 2 || op == "record" && len(args) < 3 || op == "verify" && len(args) != 2 {
		return nil, errors.New("mpm record @author/model:version ROOT FILE... | mpm verify @author/model:version ROOT")
	}
	id, root := args[0], args[1]
	path, e := manifestPath(id)
	if e != nil {
		return nil, e
	}
	var saved versionLock
	paths := args[2:]
	if op == "verify" {
		if e := loadVersion(path, &saved); e != nil {
			return nil, e
		}
		for _, entry := range saved.Manifest.Files {
			paths = append(paths, entry.Path)
		}
	}
	m, e := lockAt(root, id, paths)
	if e != nil {
		return nil, e
	}
	return finishVersion(op, path, m, saved)
}
func finishVersion(op, path string, m Manifest, saved versionLock) (any, error) {
	current := versionLock{m, sum(m)}
	if op == "record" {
		if e := os.MkdirAll(filepath.Dir(path), 0755); e != nil {
			return nil, e
		}
		data, e := json.MarshalIndent(current, "", "  ")
		if e != nil {
			return nil, e
		}
		e = publish(path, append(data, '\n'))
		if errors.Is(e, os.ErrExist) {
			if e = loadVersion(path, &saved); e != nil {
				return nil, e
			}
			if saved.SHA != current.SHA {
				return nil, fmt.Errorf("%s already exists with different contents; choose a new version", path)
			}
		} else if e != nil {
			return nil, e
		}
	} else if current.SHA != saved.SHA {
		if !slices.Equal(m.Files, saved.Manifest.Files) {
			return nil, fmt.Errorf("file list, size or SHA-256 differs from %s", path)
		}
		return nil, fmt.Errorf("release identity differs from %s", path)
	}
	return map[string]any{"path": filepath.ToSlash(path), "sha256": current.SHA, "files": len(m.Files)}, nil
}
func loadVersion(path string, out *versionLock) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return decodeVersion(b, path, out)
}
func decodeVersion(b []byte, path string, out *versionLock) error {
	if json.Unmarshal(b, out) != nil || sum(out.Manifest) != out.SHA {
		return fmt.Errorf("invalid manifest or checksum: %s", path)
	}
	return nil
}

func parseRelease(id string) (Manifest, error) {
	p := release.FindStringSubmatch(id)
	if p == nil {
		return Manifest{}, errors.New("expected @author/model:version")
	}
	for i := 1; i <= 3; i++ {
		p[i] = strings.ToLower(p[i])
		if !filepath.IsLocal(p[i]) || strings.HasSuffix(p[i], ".") {
			return Manifest{}, errors.New("invalid release component")
		}
	}
	return Manifest{Author: p[1], Name: p[2], Version: p[3]}, nil
}
func manifestPath(id string) (string, error) {
	m, e := parseRelease(id)
	if e != nil {
		return "", e
	}
	return filepath.Join("manifests", m.Author, m.Name, m.Version+".json"), nil
}

// The remote and destination come from the caller, never from Git data.
func restoreVersion(args []string, copyFile func([]string) (any, error)) (any, error) {
	if len(args) != 4 && (len(args) != 6 || args[4] != "--ref") {
		return nil, errors.New("mpm restore ID FILE REMOTE DEST [--ref GIT_REF]")
	}
	id, file, src, dst := args[0], args[1], args[2], args[3]
	manifest, e := manifestPath(id)
	if e != nil {
		return nil, e
	}
	if _, remote, e := parseRemote(src); e != nil || !remote {
		return nil, errors.New("restore requires a remote source")
	}
	var saved versionLock
	if len(args) == 4 {
		if e = loadVersion(manifest, &saved); e != nil {
			return nil, e
		}
	} else {
		ref, e := exec.Command("git", "rev-parse", "--verify", "--end-of-options", args[5]+"^{commit}").Output()
		if e != nil {
			return nil, errors.New("unknown Git commit")
		}
		data, err := exec.Command("git", "cat-file", "blob", strings.TrimSpace(string(ref))+":"+filepath.ToSlash(manifest)).Output()
		if err != nil {
			return nil, errors.New("manifest absent from Git revision")
		}
		if err = decodeVersion(data, manifest, &saved); err != nil {
			return nil, err
		}
	}
	m := saved.Manifest
	if "@"+m.Author+"/"+m.Name+":"+m.Version != strings.ToLower(id) {
		return nil, errors.New("manifest identity mismatch")
	}
	for _, entry := range m.Files {
		if entry.Path == filepath.ToSlash(file) {
			if st, err := os.Stat(dst); err == nil && st.IsDir() {
				return nil, errors.New("specify an explicit output file")
			}
			if _, remote, e := parseRemote(dst); e != nil || remote {
				return nil, errors.New("restore requires a local destination")
			}
			return copyFile([]string{"cp", src, dst, "--sha256", entry.SHA})
		}
	}
	return nil, errors.New("file not found in manifest")
}
