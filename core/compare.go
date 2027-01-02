package core

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const compareUsage = "compare LOCAL REMOTE [--recursive] [--download]"
const compareBlock = 4 << 20

func parseCompare(a []string) (FileRequest, error) {
	if len(a) < 3 || a[1] == "" {
		return FileRequest{}, errors.New(compareUsage)
	}
	r, ok, e := ParseRemote(a[2])
	if e != nil || !ok {
		return FileRequest{}, errors.New(compareUsage)
	}
	if _, remote, e := ParseRemote(a[1]); remote || e != nil {
		return FileRequest{}, errors.New("compare requires a local source")
	}
	seen := map[string]bool{}
	for _, opt := range a[3:] {
		if seen[opt] || (opt != "--download" && opt != "--recursive") {
			return FileRequest{}, errors.New(compareUsage)
		}
		seen[opt] = true
	}
	if r.Dir && !seen["--recursive"] {
		return FileRequest{}, errors.New("use --recursive for directories")
	}
	return FileRequest{Args: a, Remote: r, RemoteSrc: true}, nil
}

// CompareObject contains no download URLs or credentials. Revision is not a checksum.
type CompareObject struct {
	ID, Name, Revision, SHA256 string
	Size                       int64
	Dir, Unsupported           bool
	Blocks                     []string
}
type CompareFS struct {
	Provider, Identity string
	Stat               func(Remote, bool) (CompareObject, error)
	List               func(CompareObject) ([]CompareObject, error)
	Media              func(context.Context, CompareObject) (*http.Response, error)
}
type CompareResult struct {
	BlockSize  int64  `json:"blockSize,omitempty"`
	Path       string `json:"path"`
	ID         string `json:"id,omitempty"`
	Bytes      int64  `json:"bytes"`
	Status     string `json:"status"`
	Method     string `json:"method,omitempty"`
	SHA256     string `json:"localSha256,omitempty"`
	Blocks     int    `json:"blocks,omitempty"`
	Matched    int    `json:"matched,omitempty"`
	Downloaded int64  `json:"downloadedFileBytes"`
	Previous   bool   `json:"previouslyVerified,omitempty"`
}
type CompareReport struct {
	Provider     string          `json:"provider"`
	ContentMatch bool            `json:"contentMatch"`
	Downloaded   int64           `json:"downloadedFileBytes"`
	Files        []CompareResult `json:"files"`
}

func (r CompareReport) ExitCode() int {
	if !r.ContentMatch {
		return 2
	}
	return 0
}

func digestOK(s string, n int) bool {
	if len(s) != 2*n {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}

// The official desktop client and API uploads may use different layouts.
// For two or more blocks only one power-of-two width can cover the exact count.
func blockWidth(o CompareObject) int64 {
	if o.Size <= 0 || len(o.Blocks) == 0 {
		return 0
	}
	for _, b := range o.Blocks {
		if !digestOK(b, md5.Size) {
			return 0
		}
	}
	for width := int64(compareBlock); width <= 32<<20; width *= 2 {
		if int64(len(o.Blocks)) == (o.Size-1)/width+1 {
			return width
		}
	}
	return 0
}

// A cached observation is historical evidence only. It never promotes an
// unavailable checksum to a current match. Keys and values omit local paths.
func (fs CompareFS) observation(o CompareObject, r *CompareResult) error {
	if fs.Identity == "" || o.Revision == "" || r.SHA256 == "" {
		return nil
	}
	dir, e := os.UserConfigDir()
	if e != nil {
		return e
	}
	dir = filepath.Join(dir, ConfigNamespace, "verified")
	key := sum([]any{fs.Provider, fs.Identity, o.ID, o.Size, o.Revision, r.SHA256})
	p := filepath.Join(dir, key+".json")
	if r.Status == "unverified" {
		var old struct{ Key string }
		b, e := os.ReadFile(p)
		r.Previous = e == nil && json.Unmarshal(b, &old) == nil && old.Key == key
		return nil
	}
	if r.Status != "match" {
		return nil
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	data, _ := json.Marshal(map[string]any{"key": key, "method": r.Method, "verifiedAt": time.Now().UTC(), "sha256": r.SHA256, "bytes": o.Size})
	return writeAtomic(p, data, true)
}
func (fs CompareFS) one(ctx context.Context, local string, o CompareObject, download bool) (CompareResult, error) {
	r := CompareResult{ID: o.ID, Bytes: o.Size, Status: "unverified"}
	if o.ID == "" || o.Dir || o.Size < 0 {
		return r, errors.New("expected remote file with ID and size")
	}
	if o.Unsupported {
		return r, nil
	}
	st, e := os.Lstat(local)
	if e != nil {
		return r, e
	}
	if !st.Mode().IsRegular() {
		return r, errors.New("expected local regular file, not a link")
	}
	if st.Size() != o.Size {
		r.Status = "different"
		r.Method = "size"
		return r, nil
	}
	f, e := os.Open(local)
	if e != nil {
		return r, e
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return r, errors.New("local file replaced before comparison")
	}
	whole := sha256.New()
	width := int64(compareBlock)
	if !download && !digestOK(o.SHA256, sha256.Size) {
		r.BlockSize = blockWidth(o)
		if r.BlockSize > 0 {
			width = r.BlockSize
		}
	}
	buf := make([]byte, 128<<10)
	for off := int64(0); off < o.Size; off += width {
		if e = ctx.Err(); e != nil {
			return r, e
		}
		n := min(width, o.Size-off)
		var dst io.Writer = whole
		var part hash.Hash
		if r.BlockSize > 0 {
			part = md5.New()
			dst = io.MultiWriter(whole, part)
		}
		got, err := io.CopyBuffer(dst, io.LimitReader(f, n), buf)
		if err != nil {
			return r, err
		}
		if got != n {
			return r, io.ErrUnexpectedEOF
		}
		if part != nil {
			if strings.EqualFold(o.Blocks[r.Blocks], hex.EncodeToString(part.Sum(nil))) {
				r.Matched++
			}
			r.Blocks++
		}
	}
	r.SHA256 = hex.EncodeToString(whole.Sum(nil))
	var equal bool
	switch {
	case download:
		r.Method = "stream-sha256"
		remoteHash := sha256.New()
		r.Downloaded, e = ReadMedia(ctx, func(c context.Context, _ int64) (*http.Response, error) { return fs.Media(c, o) }, remoteHash, buf, 0, o.Size, 90*time.Second)
		if e != nil {
			return r, e
		}
		if r.Downloaded != o.Size {
			return r, errors.New("remote stream size changed")
		}
		equal = r.SHA256 == hex.EncodeToString(remoteHash.Sum(nil))
	case digestOK(o.SHA256, sha256.Size):
		r.Method = "sha256"
		equal = strings.EqualFold(r.SHA256, o.SHA256)
	case r.BlockSize > 0:
		r.Method = "block-md5"
		equal = r.Blocks == r.Matched
	}
	if r.Method != "" {
		r.Status = "different"
		if equal {
			r.Status = "match"
		}
	}
	after, e := os.Lstat(local)
	if e != nil || !os.SameFile(st, after) || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return r, errors.New("local file changed during comparison")
	}
	return r, nil
}

func (fs CompareFS) Run(ctx context.Context, req FileRequest) (CompareReport, error) {
	report := CompareReport{Provider: fs.Provider, ContentMatch: true, Files: []CompareResult{}}
	a, root := req.Args, req.Remote
	download := slices.Contains(a[3:], "--download")
	tree := slices.Contains(a[3:], "--recursive")
	add := func(r CompareResult) {
		report.Files = append(report.Files, r)
		report.Downloaded += r.Downloaded
		if r.Status != "match" {
			report.ContentMatch = false
		}
	}
	compare := func(rel, local string, remote Remote, listed *CompareObject) error {
		o, e := fs.Stat(remote, !download)
		if e != nil {
			return e
		}
		if listed != nil && (o.ID != listed.ID || o.Name != listed.Name || o.Size != listed.Size || o.Revision != listed.Revision) {
			return errors.New("remote listing changed")
		}
		r, e := fs.one(ctx, local, o, download)
		if e != nil {
			return e
		}
		r.Path = rel
		if r.SHA256 != "" {
			after, e := fs.Stat(remote, false)
			if e != nil {
				return e
			}
			if after.ID != o.ID || after.Name != o.Name || after.Dir || after.Size != o.Size || after.Revision != o.Revision || after.SHA256 != o.SHA256 {
				return errors.New("remote file changed during comparison")
			}
			if e = fs.observation(o, &r); e != nil {
				return e
			}
		}
		add(r)
		return nil
	}
	if !tree {
		e := compare(filepath.Base(a[1]), a[1], root, nil)
		return report, e
	}
	st, e := os.Lstat(a[1])
	if e != nil || !st.IsDir() {
		return report, errors.New("expected local directory")
	}
	top, e := fs.Stat(root, false)
	if e != nil {
		return report, e
	}
	if !top.Dir {
		return report, errors.New("expected remote directory")
	}
	local := map[string]string{}
	cloudFiles := map[string]CompareObject{}
	names := []string{}
	e = filepath.WalkDir(a[1], func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("non-regular entry in local tree")
		}
		rel, e := filepath.Rel(a[1], p)
		if e != nil {
			return e
		}
		k := filepath.ToSlash(rel)
		local[k] = p
		names = append(names, k)
		return nil
	})
	if e != nil {
		return report, e
	}
	seen := map[string]bool{}
	var walk func(string, CompareObject) error
	walk = func(prefix string, dir CompareObject) error {
		if seen[dir.ID] {
			return errors.New("repeated remote directory")
		}
		seen[dir.ID] = true
		list, e := fs.List(dir)
		if e != nil {
			return e
		}
		siblings := map[string]bool{}
		for _, v := range list {
			if v.ID == "" || v.Name == "" || v.Name == "." || v.Name == ".." || strings.ContainsAny(v.Name, "/\\\x00") || siblings[v.Name] {
				return errors.New("ambiguous or invalid remote entry")
			}
			siblings[v.Name] = true
			key := prefix + v.Name
			if v.Dir {
				if e = walk(key+"/", v); e != nil {
					return e
				}
				continue
			}
			cloudFiles[key] = v
			if _, ok := local[key]; !ok {
				names = append(names, key)
			}
		}
		return nil
	}
	if e = walk("", top); e != nil {
		return report, e
	}
	slices.Sort(names)
	for _, name := range names {
		p, here := local[name]
		o, there := cloudFiles[name]
		switch {
		case !here:
			add(CompareResult{Path: name, Status: "remote-only", ID: o.ID, Bytes: o.Size})
		case !there:
			add(CompareResult{Path: name, Status: "local-only"})
		default:
			if e = compare(name, p, Remote{Account: root.Account, ID: o.ID}, &o); e != nil {
				return report, fmt.Errorf("%s: %w", name, e)
			}
		}
	}
	if len(report.Files) == 0 {
		report.ContentMatch = false
	}
	return report, nil
}
