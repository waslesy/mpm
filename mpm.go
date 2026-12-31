package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

func digest(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	hash, _, e := hashFile(f)
	return hash, e
}
func hashFile(f *os.File) (string, int64, error) {
	h := sha256.New()
	n, e := io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), n, e
}

type Entry struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	SHA   string `json:"sha256"`
}
type Manifest struct {
	Author  string  `json:"author"`
	Name    string  `json:"name"`
	Version string  `json:"version"`
	Files   []Entry `json:"files"`
}

func sum(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }

var release = regexp.MustCompile(`^@([A-Za-z0-9][A-Za-z0-9._-]*)/([A-Za-z0-9][A-Za-z0-9._-]*):([A-Za-z0-9][A-Za-z0-9._-]*)$`)

func lock(id string, paths []string) (Manifest, error) {
	return lockAt(".", id, paths)
}
func lockAt(root, id string, paths []string) (Manifest, error) {
	m, e := parseRelease(id)
	if e != nil {
		return m, e
	}
	m.Files, e = fileEntries(root, paths)
	return m, e
}

func fileEntries(root string, paths []string) ([]Entry, error) {
	files := make([]Entry, 0, len(paths))
	if len(paths) == 0 {
		return nil, fmt.Errorf("expected relative files")
	}
	base, e := os.OpenRoot(root)
	if e != nil {
		return nil, e
	}
	defer base.Close()
	seen := map[string]bool{}
	for _, path := range paths {
		slash := filepath.ToSlash(path)
		if !filepath.IsLocal(path) || strings.Contains("/"+slash+"/", "/../") || strings.ContainsAny(slash, `\:`) {
			return nil, fmt.Errorf("unsafe relative path %q", path)
		}
		key := filepath.ToSlash(filepath.Clean(path))
		if seen[key] {
			return nil, fmt.Errorf("duplicate path %q", key)
		}
		seen[key] = true
		file, e := base.Open(key)
		if e != nil {
			return nil, e
		}
		info, e := file.Stat()
		if e != nil {
			file.Close()
			return nil, e
		}
		if !info.Mode().IsRegular() {
			file.Close()
			return nil, fmt.Errorf("not regular: %s", path)
		}
		hash, n, e := hashFile(file)
		file.Close()
		if e != nil {
			return nil, e
		}
		if n != info.Size() {
			return nil, fmt.Errorf("file size changed: %s", path)
		}
		files = append(files, Entry{key, info.Size(), hash})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

type Item struct {
	Path                         string
	Bytes                        int64
	AliasOf, DuplicateOf, SHA256 string
}
type Report struct {
	LogicalBytes, DistinctFileBytes, DuplicateBytes int64
	Aliases                                         int
	Files                                           []*Item
	Skipped                                         []string
}

func scan(roots []string) (Report, error) {
	var r Report
	groups := map[int64][]*Item{}
	seen := map[string]bool{}
	for _, root := range roots {
		abs, e := filepath.Abs(root)
		if e != nil {
			return r, e
		}
		e = filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				r.Skipped = append(r.Skipped, path)
				return nil
			}
			if d.IsDir() {
				switch strings.ToLower(d.Name()) {
				case ".git", ".venv", "credentials", "images", "input", "raw":
					r.Skipped = append(r.Skipped, path)
					return filepath.SkipDir
				}
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".safetensors", ".ckpt", ".pt", ".pth", ".gguf", ".bin":
			default:
				return nil
			}
			if seen[path] {
				return nil
			}
			seen[path] = true
			fi, e := d.Info()
			if e != nil {
				return e
			}
			if !fi.Mode().IsRegular() {
				return nil
			}
			n := fi.Size()
			i := &Item{Path: path, Bytes: n}
			r.Files = append(r.Files, i)
			r.LogicalBytes += n
			groups[n] = append(groups[n], i)
			r.DistinctFileBytes += n
			return nil
		})
		if e != nil {
			return r, e
		}
	}
	for n, g := range groups {
		if len(g) < 2 {
			continue
		}
		physical := map[[2]uint64]string{}
		hashes := map[string]string{}
		for _, i := range g {
			id, e := physicalID(i.Path)
			if e != nil {
				return r, e
			}
			if first, ok := physical[id]; ok {
				i.AliasOf = first
				r.Aliases++
				r.DistinctFileBytes -= n
				continue
			}
			physical[id] = i.Path
		}
		if len(physical) == 1 {
			continue
		}
		for _, i := range g {
			if i.AliasOf != "" {
				continue
			}
			h, e := digest(i.Path)
			if e != nil {
				return r, e
			}
			i.SHA256 = h
			if path, ok := hashes[h]; ok {
				i.DuplicateOf = path
				r.DuplicateBytes += n
			} else {
				hashes[h] = i.Path
			}
		}
	}
	return r, nil
}
