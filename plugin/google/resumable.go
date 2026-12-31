//go:build !no_google

package google

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const driveChunk = 8 << 20

func drivePartSize() (int64, error) {
	switch os.Getenv("KILN_DRIVE_CHUNK_MIB") {
	case "", "8":
		return driveChunk, nil
	case "16":
		return 16 << 20, nil
	case "32":
		return 32 << 20, nil
	default:
		return 0, errors.New("KILN_DRIVE_CHUNK_MIB must be 8, 16 or 32")
	}
}

func (c cloud) resumeUpload(src *os.File, size int64, meta *drive.File, alias string) (core.Receipt, error) {
	var zero core.Receipt
	chunk, e := drivePartSize()
	if e != nil {
		return zero, e
	}
	p, lock, e := core.UploadLock("drive", c.identity, meta.Parents[0], meta.Name)
	if e != nil {
		return zero, e
	}
	defer lock.Close()
	// Hash and fetch destination metadata concurrently. Never start a session before both finish.
	hashed := make(chan string, 1)
	go func() {
		h := sha256.New()
		n, err := io.CopyBuffer(h, io.NewSectionReader(src, 0, size+1), make([]byte, 512<<10))
		if err != nil || n != size {
			hashed <- ""
			return
		}
		hashed <- fmt.Sprintf("%x", h.Sum(nil))
	}()
	existing, e := c.find(meta.Parents[0], meta.Name)
	digest := <-hashed
	if e != nil {
		return zero, e
	}
	if digest == "" {
		return zero, errors.New("cannot read stable upload source")
	}
	state, e := core.ReadUpload(p, digest)
	if e != nil {
		return zero, e
	}
	finish := func(out *drive.File) (core.Receipt, error) {
		if out.Id != state.ID || out.Trashed || out.Name != meta.Name {
			return zero, errors.New("unexpected Drive upload result")
		}
		rec, e := verify(alias, out, size, state.SHA)
		if e == nil {
			e = os.Remove(p)
		}
		return rec, e
	}
	if existing != nil {
		if existing.Id == state.ID {
			return finish(existing)
		}
		return zero, errors.New("destination exists; choose a new name")
	}
	if state.ID == "" {
		ids, e := c.s.Files.GenerateIds().Count(1).Space("drive").Context(c.ctx).Do()
		if e != nil {
			return zero, apiErr(e)
		}
		if len(ids.Ids) != 1 || ids.Ids[0] == "" {
			return zero, errors.New("missing Drive upload ID")
		}
		state.ID = ids.Ids[0]
		if e = state.Save(p); e != nil {
			return zero, e
		}
	} else {
		out, e := c.s.Files.Get(state.ID).Fields(fields).Context(c.ctx).Do()
		if e == nil {
			return finish(out)
		}
		var g *googleapi.Error
		if !errors.As(e, &g) || g.Code != 404 {
			return zero, apiErr(e)
		}
	}
	meta.Id = state.ID
	client := *c.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Timeout = 5 * time.Minute
	base := strings.TrimSuffix(c.s.BasePath, "drive/v3/")
	endpoint := base + "upload/drive/v3/files?uploadType=resumable&fields=" + url.QueryEscape(fields)
	probe := state.Session != ""
	if probe && !validSession(base, state.Session) {
		return zero, errors.New("invalid saved Drive session")
	}
	var off int64
	retries := 0
	renewed := false

	for {
		if state.Session == "" {
			data, e := json.Marshal(meta)
			if e != nil {
				return zero, e
			}
			req, e := http.NewRequestWithContext(c.ctx, "POST", endpoint, bytes.NewReader(data))
			if e != nil {
				return zero, errors.New("invalid Drive endpoint")
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Upload-Content-Length", fmt.Sprint(size))
			req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
			resp, e := client.Do(req)
			if e != nil {
				return zero, apiErr(e)
			}
			resp.Body.Close()
			if resp.StatusCode == 409 {
				out, e := c.s.Files.Get(state.ID).Fields(fields).Context(c.ctx).Do()
				if e != nil {
					return zero, apiErr(e)
				}
				return finish(out)
			}
			if resp.StatusCode != 200 {
				return zero, fmt.Errorf("Drive upload start HTTP %d", resp.StatusCode)
			}
			state.Session = resp.Header.Get("Location")
			if !validSession(base, state.Session) {
				return zero, errors.New("invalid Drive session location")
			}
			if e = state.Save(p); e != nil {
				return zero, e
			}
			probe = false
			off = 0
		}

		next, out, status, e := drivePut(c.ctx, &client, state.Session, src, off, size, chunk, probe)
		if e == nil && out != nil {
			return finish(out)
		}
		if status == 404 && !renewed {
			renewed = true
			state.Session = ""
			continue
		}
		if e == nil && status == 308 && (probe || next > off) {
			if next > off {
				retries = 0
			}
			off = next
			probe = false
			continue
		}
		if e != nil && status != 0 {
			return zero, e
		}
		if retries >= 3 || status != 0 && status != 308 && status != 429 && status < 500 {
			return zero, fmt.Errorf("Drive upload paused at %d (HTTP %d); repeat cp to resume", off, status)
		}
		if err := core.WaitRetry(c.ctx, time.Second<<retries); err != nil {
			return zero, err
		}
		retries++
		probe = true
	}
}
func validSession(base, raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.User != nil {
		return false
	}
	b, e := url.Parse(base)
	return e == nil && u.Scheme == b.Scheme && u.Host == b.Host && strings.HasPrefix(u.Path, "/upload/drive/v3/files") && u.Query().Get("upload_id") != ""
}
func drivePut(ctx context.Context, client *http.Client, session string, src io.ReaderAt, off, size, chunk int64, probe bool) (int64, *drive.File, int, error) {
	n := min(chunk, size-off)
	var body io.Reader
	contentRange := fmt.Sprintf("bytes */%d", size)
	if !probe {
		reader := uploadReaders.Get().(*bufio.Reader)
		reader.Reset(io.NewSectionReader(src, off, n))
		body = &chunkReader{r: reader}
		contentRange = fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, size)
	}
	req, e := http.NewRequestWithContext(ctx, "PUT", session, body)
	if e != nil {
		return 0, nil, 400, errors.New("invalid Drive upload URI")
	}
	if !probe {
		req.ContentLength = n
	}
	req.Header.Set("Content-Range", contentRange)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, e := client.Do(req)
	if e != nil {
		return 0, nil, 0, apiErr(e)
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	switch status {
	case 200, 201:
		var out drive.File
		if json.NewDecoder(resp.Body).Decode(&out) != nil {
			return 0, nil, 0, errors.New("incomplete Drive upload response")
		}
		return size, &out, status, nil
	case 308:
		io.Copy(io.Discard, resp.Body)
		r := resp.Header.Get("Range")
		if r == "" {
			return 0, nil, status, nil
		}
		v, ok := strings.CutPrefix(r, "bytes=0-")
		end, e := strconv.ParseInt(v, 10, 64)
		if !ok || e != nil || end < 0 || end >= size-1 || (!probe && end >= off+n) {
			return 0, nil, status, errors.New("invalid Drive acknowledgement range")
		}
		return end + 1, nil, status, nil
	}
	return 0, nil, status, nil
}

// Transport can keep reading after Do returns; recycle only on request body close.
var uploadReaders = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, 512<<10) }}

type chunkReader struct {
	mu sync.Mutex
	r  *bufio.Reader
}

func (c *chunkReader) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.r == nil {
		return 0, io.ErrClosedPipe
	}
	return c.r.Read(p)
}
func (c *chunkReader) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.r != nil {
		c.r.Reset(nil)
		uploadReaders.Put(c.r)
		c.r = nil
	}
	return nil
}
