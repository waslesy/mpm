package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHotReadBatch(t *testing.T) {
	v := vault(t.TempDir())
	x := account{Provider: "fixture", Client: "client", Refresh: "fake", Identity: "one"}
	if e := v.save("lab", x); e != nil {
		t.Fatal(e)
	}
	opens, calls := 0, 0
	storagePlugins["fixture"] = &storagePlugin{open: func(ctx context.Context, v vault, bound account, name string) (fileSession, error) {
		opens++
		return func(r fileRequest) (any, error) {
			calls++
			if calls == 2 {
				x.Identity = "two"
				if e := v.store(name, x, true); e != nil {
					t.Fatal(e)
				}
			}
			return bound.Identity, nil
		}, nil
	}}
	defer delete(storagePlugins, "fixture")
	var out bytes.Buffer
	input := `["ls","lab:/"]
["stat","lab:/model"]
["stat","lab:/other"]
`
	if e := v.readBatch(t.Context(), "lab", strings.NewReader(input), &out, time.Second); e != nil || opens != 2 || calls != 3 || out.String() != "\"one\"\n\"one\"\n\"two\"\n" {
		t.Fatal(e, opens, calls, out.String())
	}
	for _, op := range []string{`["ls","bd:/"]`, `["cp","lab:/f","dst"]`, `["empty-trash","lab"]`, `["stat"]`, `["mkdir","lab:/new"]`} {
		if e := v.readBatch(t.Context(), "lab", strings.NewReader(op), io.Discard, time.Second); e == nil || calls != 3 {
			t.Fatal(op)
		}
	}
	if e := os.Remove(v.path("lab")); e != nil {
		t.Fatal(e)
	}
	if e := v.readBatch(t.Context(), "lab", strings.NewReader(input), io.Discard, time.Second); e == nil {
		t.Fatal("unlinked account")
	}
}
func TestBatchIdleOnlyBetweenReads(t *testing.T) {
	v := vault(t.TempDir())
	if e := v.save("lab", account{Provider: "fixture", Identity: "mock", Refresh: "mock", Client: "mock"}); e != nil {
		t.Fatal(e)
	}
	storagePlugins["fixture"] = &storagePlugin{open: func(ctx context.Context, v vault, x account, name string) (fileSession, error) {
		return func(r fileRequest) (any, error) { time.Sleep(130 * time.Millisecond); return 1, ctx.Err() }, nil
	}}
	defer delete(storagePlugins, "fixture")
	r, w := io.Pipe()
	defer w.Close()
	defer r.Close()
	go fmt.Fprintln(w, `["stat","lab:/x"]`)
	var out bytes.Buffer
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if e := v.readBatch(ctx, "lab", r, &out, 80*time.Millisecond); e != nil || out.String() != "1\n" || time.Since(start) < 200*time.Millisecond {
		t.Fatal(e, out.String())
	}
}
