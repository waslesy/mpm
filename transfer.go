package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Revision identifies a remote snapshot; only SHA256 is a content check.
type downloadFile struct {
	ID, Name, Revision, SHA256 string
	Size                       int64
}

type receipt struct {
	Account, ID, Name, SHA256 string
	Bytes                     int64
}

func uploadSource(src string) (*os.File, int64, error) {
	f, e := os.Open(src)
	if e != nil {
		return nil, 0, e
	}
	st, e := f.Stat()
	if e == nil && st.Mode().IsRegular() {
		return f, st.Size(), nil
	}
	f.Close()
	if e == nil {
		e = errors.New("expected regular local file")
	}
	return nil, 0, e
}
func receive(ctx context.Context, a, identity, dst string, f downloadFile, get mediaGet) (receipt, error) {
	return receiveWith(ctx, a, identity, dst, f, func(w io.Writer, buf []byte, off int64) (int64, error) {
		return readMedia(ctx, get, w, buf, off, f.Size, 90*time.Second)
	})
}
func receiveWith(ctx context.Context, a, identity, dst string, f downloadFile, read func(io.Writer, []byte, int64) (int64, error)) (receipt, error) {
	var zero receipt
	tmp, release, e := openPartial(dst, identity, f)
	if e != nil {
		return zero, e
	}
	keep := resumableDownload(f)
	defer func() { tmp.Close(); release(!keep) }()
	h := sha256.New()
	buf := make([]byte, 256<<10)
	offset, e := io.CopyBuffer(h, io.LimitReader(tmp, f.Size+1), buf)
	if e != nil {
		return zero, e
	}
	if offset > f.Size {
		keep = false
		return zero, errors.New("partial larger than source; retry download")
	}
	writer := io.MultiWriter(tmp, h)
	for failures := 0; offset < f.Size || f.Size == 0; {
		n, err := read(writer, buf, offset)
		offset += n
		if err == nil {
			break
		}
		var local *os.PathError
		if errors.As(err, &local) {
			return zero, local
		}
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if n >= 8<<20 {
			failures = 0
		}
		if !keep || failures >= 4 || offset >= f.Size || !errors.Is(err, errMediaInterrupted) {
			return zero, err
		}
		if err := waitRetry(ctx, time.Second<<failures); err != nil {
			return zero, err
		}
		failures++
	}
	digest := fmt.Sprintf("%x", h.Sum(nil))
	if offset != f.Size || f.SHA256 != "" && !strings.EqualFold(f.SHA256, digest) {
		keep = false
		return zero, errors.New("download SHA-256 or size mismatch")
	}
	if e = finishDownload(tmp, dst); e != nil {
		return zero, e
	}
	keep = false
	return receipt{a, f.ID, f.Name, digest, offset}, nil
}

func targetPath(dst, name string) (string, error) {
	if st, err := os.Stat(dst); err == nil && st.IsDir() {
		if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:") || name == "." || name == "" {
			return "", errors.New("specify an explicit local file name")
		}
		dst = filepath.Join(dst, name)
	}
	if _, e := os.Lstat(dst); e == nil {
		return "", errors.New("local destination already exists")
	} else if !os.IsNotExist(e) {
		return "", e
	}
	return dst, nil
}
func finishDownload(tmp *os.File, dst string) error {
	if e := tmp.Sync(); e != nil {
		return e
	}
	if e := tmp.Close(); e != nil {
		return e
	}
	return os.Link(tmp.Name(), dst)
}

type mediaGet func(context.Context, int64) (*http.Response, error)

var errMediaInterrupted = errors.New("download interrupted")

func waitRetry(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// Time only inactivity, never the total duration of a large transfer.
func readMedia(parent context.Context, get mediaGet, dst io.Writer, buf []byte, off, size int64, idle time.Duration) (int64, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	resp, e := get(ctx, off)
	if e != nil {
		if ctx.Err() != nil || errors.Is(e, errMediaInterrupted) {
			return 0, fmt.Errorf("%w: connection unavailable", errMediaInterrupted)
		}
		return 0, e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 && resp.StatusCode <= 504 {
		return 0, fmt.Errorf("%w: HTTP %d", errMediaInterrupted, resp.StatusCode)
	}
	if off == 0 && resp.StatusCode != 200 || off > 0 && (resp.StatusCode != 206 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", off, size-1, size)) {
		return 0, fmt.Errorf("unexpected download range (HTTP %d); stopped before append", resp.StatusCode)
	}
	timer.Reset(idle)
	n, e := io.CopyBuffer(dst, io.LimitReader(activeReader{resp.Body, timer, idle}, size-off+1), buf)
	if e == nil && off+n < size {
		e = io.ErrUnexpectedEOF
	}
	if e != nil {
		var local *os.PathError
		if errors.As(e, &local) {
			return n, local
		}
		if ctx.Err() != nil {
			return n, fmt.Errorf("%w: idle timeout", errMediaInterrupted)
		}
		if errors.Is(e, io.ErrUnexpectedEOF) {
			return n, fmt.Errorf("%w: %v", errMediaInterrupted, io.ErrUnexpectedEOF)
		}
		return n, fmt.Errorf("%w: read failed (%T)", errMediaInterrupted, e)
	}
	return n, nil
}

type activeReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (a activeReader) Read(p []byte) (int, error) {
	n, e := a.r.Read(p)
	if n > 0 {
		a.timer.Reset(a.idle)
	}
	return n, e
}
