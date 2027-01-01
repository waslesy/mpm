//go:build !no_baidu

package baidu

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"io"
	"mime/multipart"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const panChunk = 4 << 20

func (b pan) upload(r core.Remote, src string) (any, error) {
	p := b.path(r)
	if r.ID != "" {
		dir, _, e := b.stat(r, false)
		if e != nil {
			return nil, e
		}
		if dir.Dir != 1 {
			return nil, errors.New("expected Baidu folder ID")
		}
		p = dir.Path
	}
	if r.Dir || r.ID != "" {
		p = path.Join(p, filepath.Base(src))
	}
	if !b.inside(p) {
		return nil, errors.New("outside Baidu directory grant")
	}
	f, size, e := core.UploadSource(src)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if size == 0 {
		return nil, errors.New("Baidu upload requires a nonempty regular file")
	}
	key, lock, e := core.UploadLock("baidu", b.x.Identity, b.x.Client, p)
	if e != nil {
		return nil, e
	}
	defer lock.Close()
	state, e := core.LoadUpload(key)
	if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	if e == nil && state.SHA == "" {
		return nil, errors.New("missing checkpoint digest")
	}
	chunk := partSize(state, size)
	if state.ID == "" {
		chunk, e = b.chunkSize(size)
		if e != nil {
			return nil, e
		}
	}
	if chunk == 0 || size > 20<<30 {
		return nil, errors.New("invalid Baidu upload size or checkpoint")
	}
	buf := make([]byte, min(size, 128<<10))
	var blocks []string
	h := sha256.New()
	for off := int64(0); off < size; off += chunk {
		part := md5.New()
		if e = readPart(f, off, min(size-off, chunk), io.MultiWriter(h, part), buf); e != nil {
			return nil, e
		}
		blocks = append(blocks, fmt.Sprintf("%x", part.Sum(nil)))
	}
	blockList, _ := json.Marshal(blocks)
	form := url.Values{"path": {p}, "size": {strconv.FormatInt(size, 10)}, "block_list": {string(blockList)}, "rtype": {"0"}, "isdir": {"0"}, "autoinit": {"1"}}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	if state.SHA != "" && state.SHA != digest {
		return nil, errors.New("source differs from pending upload; use a new destination")
	}
	var out panFile
	for attempt := 0; ; attempt++ {
		var pre struct {
			UploadID   string
			Missing    []int `json:"block_list"`
			ReturnType int   `json:"return_type"`
			Info       panFile
		}

		if state.ID == "" || time.Now().Unix()-state.Created >= 86400 {
			if e = b.api(panAPI+"file", url.Values{"method": {"precreate"}}, form, &pre); e != nil {
				return nil, e
			}
			if pre.ReturnType == 2 {
				out = pre.Info
				break
			}
			if pre.UploadID == "" || pre.Missing == nil || validateParts(pre.Missing, len(blocks)) != nil {
				return nil, errors.New("invalid Baidu precreate result")
			}
			state = core.UploadState{SHA: digest, Chunk: chunk, Size: size, ID: pre.UploadID, Remaining: pre.Missing, Created: time.Now().Unix()}
			if e = state.Save(key); e != nil {
				return nil, e
			}
		} else if e = validateParts(state.Remaining, len(blocks)); e != nil {
			return nil, e
		}
		if len(state.Remaining) > 0 {
			if e = b.sendParts(f, size, p, key, &state, blocks, chunk, buf); e != nil {
				return nil, e
			}
		}
		form.Del("autoinit")
		form.Set("uploadid", state.ID)
		e = b.api(panAPI+"file", url.Values{"method": {"create"}}, form, &out)
		if e == nil {
			break
		}
		// Only a definite missing-part response permits renegotiation. Never replay an ambiguous commit.
		if attempt != 0 || !errors.Is(e, panAPIError(31363)) {
			return nil, fmt.Errorf("Baidu upload unconfirmed; stat destination: %w", e)
		}
		state = core.UploadState{SHA: digest}
		if e = state.Save(key); e != nil {
			return nil, e
		}
		form.Del("uploadid")
		form.Set("autoinit", "1")
	}
	if out.ID == "" || out.Path != p || out.Size != size {
		return nil, errors.New("Baidu upload receipt mismatch")
	}
	if e = os.Remove(key); e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	return panReceipt(r.Account, out, digest), nil
}

// A shortened SectionReader can return EOF without an error from CopyBuffer.
func readPart(f *os.File, off, size int64, dst io.Writer, buf []byte) error {
	n, err := io.CopyBuffer(dst, io.NewSectionReader(f, off, size), buf)
	if err == nil && n != size {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (b pan) sendParts(f *os.File, size int64, p, key string, state *core.UploadState, blocks []string, chunk int64, buf []byte) error {
	uploadID := state.ID
	q := url.Values{"method": {"locateupload"}, "appid": {"250528"}, "upload_version": {"2.0"}, "path": {p}, "uploadid": {uploadID}}
	var hosts struct{ Servers []struct{ Server string } }
	if e := b.api("https://d.pcs.baidu.com/rest/2.0/pcs/file", q, nil, &hosts); e != nil {
		return e
	}
	if len(hosts.Servers) == 0 || !baiduURL(hosts.Servers[0].Server) {
		return errors.New("missing Baidu upload server")
	}
	endpoint := strings.TrimRight(hosts.Servers[0].Server, "/") + "/rest/2.0/pcs/superfile2"
	var envelope bytes.Buffer
	w := multipart.NewWriter(&envelope)
	if _, e := w.CreateFormFile("file", "part"); e != nil {
		return e
	}
	split := envelope.Len()
	if e := w.Close(); e != nil {
		return e
	}
	header, footer := envelope.Bytes()[:split], envelope.Bytes()[split:]
	send := func(i int, buf []byte) error {
		off := int64(i) * chunk
		n := min(size-off, chunk)
		args := url.Values{"method": {"upload"}, "type": {"tmpfile"}, "path": {p}, "uploadid": {uploadID}, "partseq": {strconv.Itoa(i)}}
		for attempt := 0; ; attempt++ {
			access, err := core.SessionAccess(b.ctx, b.x)
			if err != nil {
				return err
			}
			args.Set("access_token", access)
			// Recheck before each attempt; the transport may still own a previous body.
			h := md5.New()
			if err := readPart(f, off, n, h, buf); err != nil {
				return err
			}
			if fmt.Sprintf("%x", h.Sum(nil)) != blocks[i] {
				return errors.New("source changed during upload")
			}
			body := io.MultiReader(bytes.NewReader(header), bufio.NewReaderSize(io.NewSectionReader(f, off, n), len(buf)), bytes.NewReader(footer))
			var result struct{ MD5 string }
			e := panRequest(b.ctx, endpoint, args, w.FormDataContentType(), &sizedBody{body, int64(envelope.Len()) + n}, &result)
			if e == nil {
				if !strings.EqualFold(result.MD5, blocks[i]) {
					return fmt.Errorf("part %d checksum mismatch", i)
				}
				return nil
			}
			if attempt >= 2 || !errors.Is(e, errPanNetwork) {
				return fmt.Errorf("part %d: %w", i, e)
			}
			if err := core.WaitRetry(b.ctx, time.Second<<attempt); err != nil {
				return err
			}
		}
	}
	// Workers own separate buffers. Only the checkpoint writer mutates Remaining.
	todo := slices.Clone(state.Remaining)
	var mu sync.Mutex
	var failed error
	worker := func(buf []byte) {
		for {
			mu.Lock()
			if failed != nil || len(todo) == 0 {
				mu.Unlock()
				return
			}
			i := todo[0]
			todo = todo[1:]
			mu.Unlock()
			err := send(i, buf)
			mu.Lock()
			if err == nil {
				state.Remaining = slices.DeleteFunc(state.Remaining, func(n int) bool { return n == i })
				err = state.Save(key)
			}
			if failed == nil {
				failed = err
			}
			mu.Unlock()
		}
	}
	var wg sync.WaitGroup
	if size >= 32<<20 && len(todo) > 1 && os.Getenv("KILN_PAN_SERIAL") != "1" {
		wg.Go(func() { worker(make([]byte, len(buf))) })
	}
	worker(buf)
	wg.Wait()
	return failed
}

// Keep the split stable across renewals and membership changes.
func (b pan) chunkSize(size int64) (int64, error) {
	if size < 32<<20 {
		return panChunk, nil
	}
	if size > 20<<30 {
		return 0, errors.New("Baidu file exceeds 20 GiB; use Drive or shard the model")
	}
	var user struct {
		VIP int `json:"vip_type"`
	}
	if err := b.api(panAPI+"nas", url.Values{"method": {"uinfo"}, "vip_version": {"v2"}}, nil, &user); err != nil {
		if size <= 4<<30 {
			return panChunk, nil
		}
		return 0, err
	}
	switch {
	case user.VIP == 2:
		return 32 << 20, nil
	case user.VIP == 1 && size <= 10<<30:
		return 16 << 20, nil
	case size <= 4<<30:
		return panChunk, nil
	}
	return 0, errors.New("Baidu file exceeds membership limit (4/10/20 GB); use Drive or shard the model")
}

func baiduProgress(x core.Account, r core.Remote, src string) (any, error) {
	b := pan{x: x}
	p := b.path(r)
	if r.Dir {
		p = path.Join(p, filepath.Base(src))
	}
	if !b.inside(p) {
		return nil, errors.New("outside Baidu directory grant")
	}
	key, e := core.UploadPath("baidu", x.Identity, x.Client, p)
	if e != nil {
		return nil, e
	}
	state, e := core.LoadUpload(key)
	if os.IsNotExist(e) {
		return nil, errors.New("no pending checkpoint; use stat to check the destination")
	}
	if e != nil {
		return nil, e
	}
	st, e := os.Stat(src)
	if e != nil {
		return nil, e
	}
	size := st.Size()
	if state.ID == "" {
		return nil, errors.New("Baidu upload awaiting renegotiation; repeat cp")
	}
	if size <= 0 || size > 20<<30 || state.Size != 0 && size != state.Size {
		return nil, errors.New("source size differs from checkpoint")
	}
	chunk := partSize(state, size)
	if chunk == 0 {
		return nil, errors.New("invalid saved chunk size")
	}
	parts := (size + chunk - 1) / chunk
	if e = validateParts(state.Remaining, int(parts)); e != nil {
		return nil, e
	}
	remaining := int64(0)
	for _, i := range state.Remaining {
		remaining += min(chunk, size-int64(i)*chunk)
	}
	return map[string]any{"account": r.Account, "parts": parts, "chunkBytes": chunk, "remainingParts": len(state.Remaining), "bytes": size, "pendingBytes": remaining, "sourceVerified": false, "created": state.Created}, nil
}
func partSize(s core.UploadState, size int64) int64 {
	switch s.Chunk {
	case 4 << 20, 16 << 20, 32 << 20:
		return s.Chunk
	case 0:
		return panPartSize(size) // legacy upload checkpoints
	default:
		return 0
	}
}
func panPartSize(size int64) int64 {
	if size <= 4<<30 {
		return panChunk
	}
	if size <= 10<<30 {
		return 16 << 20
	}
	return 32 << 20
}

func validateParts(parts []int, count int) error {
	seen := make([]bool, count)
	for _, i := range parts {
		if i < 0 || i >= count || seen[i] {
			return errors.New("invalid or repeated Baidu part index")
		}
		seen[i] = true
	}
	return nil
}
