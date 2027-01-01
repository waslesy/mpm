package core

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestSessionDeadlines(t *testing.T) {
	now := time.Now()
	w := sessionWindow{start: now, last: now}
	if !w.deadline().Equal(now.Add(time.Hour)) {
		t.Fatal("initial idle")
	}
	w.uploads = 2
	w.finish(now.Add(2 * time.Hour))
	if !w.deadline().Equal(now.Add(24 * time.Hour)) {
		t.Fatal("parallel upload expired")
	}
	w.finish(now.Add(4 * time.Hour))
	if !w.deadline().Equal(now.Add(5 * time.Hour)) {
		t.Fatal("not timed from final upload")
	}
	w.last = now.Add(23*time.Hour + 40*time.Minute)
	if !w.deadline().Equal(now.Add(24 * time.Hour)) {
		t.Fatal("hard cap extended")
	}
}
func TestSessionWatch(t *testing.T) {
	for _, active := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		now := time.Now().Round(0)
		w := sessionWindow{start: now, last: now.Add(-time.Hour + 40*time.Millisecond)}
		if active {
			w.uploads = 1
			w.start = now.Add(-24*time.Hour + 40*time.Millisecond)
		}
		a := localAgent{sessionWindow: w, stop: cancel, wake: make(chan struct{}, 1)}
		go a.watch(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("did not expire")
		}
		cancel()
	}
}
func TestSessionReuseAndClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Now().Round(0)
	calls := 0
	a := localAgent{sessionWindow: sessionWindow{start: now, last: now}, wake: make(chan struct{}, 1), stop: cancel, fetch: func(context.Context) (Account, error) {
		calls++
		return Account{Identity: "uid", Client: "id", Access: "test", Expires: time.Now().Unix() + 300}, nil
	}}
	for _, op := range []string{"use", "status", "use"} {
		if !a.begin(ctx, op).Info.Deadline.Equal(now.Add(time.Hour)) {
			t.Fatal("read extended the session")
		}
	}
	if calls != 1 {
		t.Fatal("no reuse")
	}
	a.lease.Expires = 0
	if a.begin(ctx, "renew").Lease == nil || calls != 2 || a.last != now {
		t.Fatal("bad renewal")
	}
	start := func() (net.Conn, chan struct{}) {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() { defer close(done); a.handle(ctx, server) }()
		client.SetDeadline(time.Now().Add(2 * time.Second))
		json.NewEncoder(client).Encode("upload")
		var r localReply
		if json.NewDecoder(client).Decode(&r) != nil || r.Lease == nil {
			t.Fatal("no lease")
		}
		return client, done
	}
	c1, d1 := start()
	c2, d2 := start()
	if a.begin(ctx, "status").Info.Uploads != 2 {
		t.Fatal("parallel count")
	}
	c1.Close()
	<-d1
	if a.begin(ctx, "status").Info.Uploads != 1 {
		t.Fatal("disconnect")
	}
	if a.begin(ctx, "close").Info.Active {
		t.Fatal("still active")
	}
	select {
	case <-d2:
	case <-time.After(time.Second):
		t.Fatal("manual close not propagated")
	}
	c2.Close()
	if a.begin(ctx, "use").Lease != nil || calls != 2 {
		t.Fatal("reopened closed session")
	}
}
