package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// Read-only, one alias, one process. A blocked input read is released on CLI exit.
func (v vault) readBatch(ctx context.Context, name string, in io.Reader, out io.Writer, idle time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines := make(chan string)
	sc := bufio.NewScanner(in)
	go func() {
		defer close(lines)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	enc := json.NewEncoder(out)
	var session fileSession
	var bound account
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(idle):
			return nil
		case line, ok := <-lines:
			if !ok {
				return sc.Err()
			}
			var args []string
			if json.Unmarshal([]byte(line), &args) != nil || len(args) < 2 || (args[0] != "ls" && args[0] != "stat") {
				return errors.New("read-batch expects JSON arrays: ls or stat only")
			}
			req, e := parseFileRequest(args)
			if e != nil {
				return e
			}
			if req.remote.account != name {
				return errors.New("read-batch account mismatch")
			}
			// Re-check the binding on each request, but reuse the live SDK if unchanged.
			x, e := v.load(name)
			if e != nil {
				return e
			}
			if session == nil || x != bound || x.Expires > 0 && x.Expires <= time.Now().Unix()+60 {
				p, e := storageFor(x)
				if e != nil {
					return e
				}
				session, e = p.open(ctx, v, x, name)
				if e != nil {
					return e
				}
				bound = x
			}
			result, e := session(req)
			if e != nil {
				return e
			}
			if e = enc.Encode(result); e != nil {
				return e
			}
		}
	}
}
