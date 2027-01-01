package core

import (
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/oauth2"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

const sessionLimit = 24 * time.Hour
const uploadIdle = time.Hour

// One private local socket per (configuration, SSH host, account). The socket
// carries authorization only. A live connection also tracks the command lifetime.
type sessionWindow struct {
	start, last time.Time
	uploads     int
}

func (s sessionWindow) deadline() time.Time {
	hard := s.start.Add(sessionLimit)
	if idle := s.last.Add(uploadIdle); s.uploads == 0 && idle.Before(hard) {
		return idle
	}
	return hard
}
func (s *sessionWindow) finish(now time.Time) {
	s.uploads--
	if s.uploads == 0 {
		s.last = now
	}
}

type sessionInfo struct {
	Active   bool      `json:"active"`
	Uploads  int       `json:"uploads"`
	Deadline time.Time `json:"deadline,omitzero"`
}
type localReply struct {
	Info    sessionInfo
	Lease   *accessLease `json:",omitempty"`
	Failure string       `json:",omitempty"`
}
type localAgent struct {
	mu sync.Mutex
	sessionWindow
	lease *accessLease
	fetch func(context.Context) (Account, error)
	wake  chan struct{}
	stop  context.CancelFunc
}

func (a *localAgent) changed() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
func (a *localAgent) begin(ctx context.Context, op string) localReply {
	if op == "close" {
		a.stop()
		return localReply{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().Round(0)
	if ctx.Err() != nil || !now.Before(a.deadline()) {
		a.stop()
		return localReply{}
	}
	if op == "status" {
		return localReply{Info: sessionInfo{true, a.uploads, a.deadline()}}
	}
	if op != "upload" && op != "use" && op != "renew" {
		return localReply{Failure: "unknown session operation"}
	}
	if a.lease == nil || a.lease.Expires <= now.Unix()+60 {
		x, e := a.fetch(ctx)
		if e != nil {
			if a.lease == nil {
				a.stop()
			}
			return localReply{Failure: "SSH authorization failed; check host key, login, helper and alias"}
		}
		if a.lease != nil && (a.lease.Identity != x.Identity || a.lease.Provider != x.Provider || a.lease.Client != x.Client || a.lease.Roots != x.Roots || a.lease.ReadOnly != x.ReadOnly || a.lease.AppName != x.AppName) {
			a.stop()
			return localReply{Failure: "remote account changed; session closed"}
		}
		if ctx.Err() != nil || !time.Now().Round(0).Before(a.deadline()) {
			a.stop()
			return localReply{}
		}
		a.lease = &accessLease{Provider: x.Provider, AppName: x.AppName, Roots: x.Roots, Identity: x.Identity, Client: x.Client, Access: x.Access, Expires: x.Expires, ReadOnly: x.ReadOnly}
	}
	if op == "upload" {
		a.uploads++
		a.changed()
	}
	return localReply{Info: sessionInfo{true, a.uploads, a.deadline()}, Lease: a.lease}
}
func (a *localAgent) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	var op string
	if json.NewDecoder(io.LimitReader(c, 128)).Decode(&op) != nil {
		return
	}
	c.SetDeadline(time.Now().Add(80 * time.Second))
	r := a.begin(ctx, op)
	if op == "upload" && r.Lease != nil {
		defer func() { a.mu.Lock(); a.finish(time.Now().Round(0)); a.mu.Unlock(); a.changed() }()
	}
	if json.NewEncoder(c).Encode(r) != nil || r.Lease == nil {
		return
	}
	c.SetDeadline(time.Time{})
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	var b [1]byte
	c.Read(b[:]) // EOF also handles client crash / Ctrl+C.
}
func (a *localAgent) watch(ctx context.Context) {
	for {
		a.mu.Lock()
		remaining := a.deadline().Sub(time.Now().Round(0))
		a.mu.Unlock()
		if remaining <= 0 {
			a.stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		case <-time.After(min(remaining, 30*time.Second)):
		}
	}
}
func sessionPath(host, name string) (string, error) {
	dir, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	dir = filepath.Join(dir, ConfigNamespace, "sessions")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 && !windowsSession {
		return "", errors.New("session directory must be private")
	}
	return filepath.Join(dir, sum([]string{host, name})[:24]+".sock"), nil
}
func runAgent(host, name string) error {
	key, e := Alias(name)
	if !sshName.MatchString(host) || e != nil || key != name {
		return errLease
	}
	path, e := sessionPath(host, name)
	if e != nil {
		return e
	}
	lock, e := LockFile(path + ".lock")
	if e != nil {
		return e
	}
	defer lock.Close()
	if st, e := os.Lstat(path); e == nil {
		if st.Mode().IsRegular() || st.IsDir() || st.Mode()&os.ModeSocket == 0 && !windowsSession {
			return errors.New("unexpected session file")
		}
		if e = os.Remove(path); e != nil {
			return e
		}
	}
	ln, e := net.Listen("unix", path)
	if e != nil {
		return e
	}
	defer ln.Close()
	now := time.Now().Round(0)
	ctx, cancel := context.WithTimeout(context.Background(), sessionLimit)
	defer cancel()
	a := localAgent{sessionWindow: sessionWindow{start: now, last: now}, stop: cancel, wake: make(chan struct{}, 1), fetch: func(ctx context.Context) (Account, error) { return fetchSSH(ctx, host, name) }}
	go a.watch(ctx)
	context.AfterFunc(ctx, func() { ln.Close() })
	var wg sync.WaitGroup
	for {
		c, e := ln.Accept()
		if e != nil {
			break
		}
		wg.Go(func() { a.handle(ctx, c) })
	}
	cancel()
	wg.Wait()
	return nil
}
func sessionConnect(ctx context.Context, host, name string, create bool) (net.Conn, error) {
	path, e := sessionPath(host, name)
	if e != nil {
		return nil, e
	}
	dial := func() (net.Conn, error) { return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path) }
	c, e := dial()
	if e == nil {
		return c, nil
	}
	if !create {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return nil, nil
		}
		return nil, e
	}
	exe, e := os.Executable()
	if e != nil {
		return nil, e
	}
	cmd := exec.Command(exe, "mpm", "_ssh-agent", host, name)
	detachAgent(cmd)
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	go cmd.Wait()
	for i := 0; i < 80; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if c, e = dial(); e == nil {
			return c, nil
		}
	}
	return nil, errors.New("local SSH session could not start; check the private config directory and socket path length")
}
func sessionCall(ctx context.Context, host, name, op string) (localReply, net.Conn, error) {
	c, e := sessionConnect(ctx, host, name, op == "upload" || op == "use")
	if e != nil || c == nil {
		return localReply{}, nil, e
	}
	c.SetDeadline(time.Now().Round(0).Add(75 * time.Second))
	var r localReply
	if json.NewEncoder(c).Encode(op) != nil || json.NewDecoder(io.LimitReader(c, 65536)).Decode(&r) != nil {
		c.Close()
		return localReply{}, nil, errors.New("local SSH session interrupted")
	}
	if r.Failure != "" {
		c.Close()
		return localReply{}, nil, errors.New(r.Failure)
	}
	if r.Lease == nil {
		c.Close()
		return r, nil, nil
	}
	c.SetDeadline(time.Time{})
	return r, c, nil
}
func withSession(ctx context.Context, host string, args []string) (context.Context, context.CancelFunc, *sessionInfo, error) {
	var name, op string
	switch args[0] {
	case "session":
		name = args[2]
		op = args[1]
	case "storage":
		name = args[1]
		op = "use"
	default:
		req, e := ParseFileRequest(args)
		if e != nil {
			return nil, nil, nil, e
		}
		name = req.Remote.Account
		op = "use"
		if args[0] == "cp" && !req.RemoteSrc {
			op = "upload"
		}
	}
	name, e := Alias(name)
	if e != nil {
		return nil, nil, nil, e
	}
	r, c, e := sessionCall(ctx, host, name, op)
	if e != nil {
		return nil, nil, nil, e
	}
	if args[0] == "session" {
		if c != nil {
			c.Close()
		}
		return nil, nil, &r.Info, nil
	}
	if c == nil || r.Lease == nil {
		return nil, nil, nil, errors.New("SSH session closed; run again to authorize")
	}
	data, _ := json.Marshal(r.Lease)
	x, e := parseLease(data, leaseRequest{})
	clear(data)
	if e != nil {
		c.Close()
		return nil, nil, nil, e
	}
	ctx, cancel := context.WithDeadline(ctx, r.Info.Deadline)
	go func() { var b [1]byte; c.Read(b[:]); cancel() }()
	ctx = context.WithValue(ctx, sshTarget{}, &sessionAccount{name: name, host: host, x: x, ctx: ctx})
	return ctx, func() { cancel(); c.Close() }, nil, nil
}

type sessionAccount struct {
	name, host string
	x          Account
	ctx        context.Context
	mu         sync.Mutex
}

// Renew through the existing agent only; never start another session for an in-flight command.
func (s *sessionAccount) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.ctx.Err(); e != nil {
		return nil, e
	}
	if s.x.Expires <= time.Now().Unix()+60 {
		r, c, e := sessionCall(s.ctx, s.host, s.name, "renew")
		if e != nil {
			return nil, e
		}
		if c == nil {
			return nil, errLease
		}
		c.Close()
		l := r.Lease
		if s.ctx.Err() != nil || l == nil || l.Identity != s.x.Identity || l.Provider != s.x.Provider || l.Client != s.x.Client || l.Access == "" || l.Expires <= time.Now().Unix()+60 {
			return nil, errLease
		}
		s.x.Access = l.Access
		s.x.Expires = l.Expires
	}
	return &oauth2.Token{AccessToken: s.x.Access, Expiry: time.Unix(s.x.Expires, 0)}, nil
}
func SessionTokens(ctx context.Context, x Account) oauth2.TokenSource {
	if s, ok := ctx.Value(sshTarget{}).(*sessionAccount); ok {
		return s
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: x.Access, Expiry: time.Unix(x.Expires, 0)})
}
func SessionAccess(ctx context.Context, x Account) (string, error) {
	if s, ok := ctx.Value(sshTarget{}).(*sessionAccount); ok {
		t, e := s.Token()
		if e != nil {
			return "", e
		}
		return t.AccessToken, nil
	}
	return x.Access, nil
}
