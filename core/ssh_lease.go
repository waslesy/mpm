package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"time"
)

// Only this allow-list crosses SSH. Never serialize Account or return it to the CLI.
type accessLease struct {
	Nonce, Alias, Provider, AppName, Roots, Identity, Client, Access string
	Expires                                                          int64
	ReadOnly                                                         bool
}
type leaseRequest struct{ Nonce, Alias string }
type sshTarget struct{}

var sshName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var errLease = errors.New("invalid or expired SSH authorization; check remote account and clocks")

func (v Vault) issueLease(ctx context.Context, in io.Reader, out io.Writer) error {
	var req leaseRequest
	if json.NewDecoder(io.LimitReader(in, 1024)).Decode(&req) != nil || len(req.Nonce) < 26 {
		return errLease
	}
	name, e := Alias(req.Alias)
	if e != nil || name != req.Alias {
		return errLease
	}
	x, e := v.Load(name)
	if e != nil {
		return errLease
	}
	p, e := storageFor(x)
	if e != nil || p.Lease == nil || x.ReadOnly && storageID(x) == "baidu" {
		return errLease
	}
	token, expires, e := p.Lease(ctx, v, x, name)
	if e != nil || token == "" || expires <= time.Now().Unix()+60 {
		return errLease
	}
	// Stable opaque IDs keep resume keys separate without transmitting the OAuth client ID.
	l := accessLease{Nonce: req.Nonce, Alias: name, Provider: x.Provider, AppName: x.AppName, Roots: x.Roots, Identity: sum(x.Identity), Client: sum(x.Client), Access: token, Expires: expires, ReadOnly: x.ReadOnly}
	return json.NewEncoder(out).Encode(l)
}

func (v Vault) serveLease(ctx context.Context) error {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		st, e := f.Stat()
		if e != nil || st.Mode()&os.ModeCharDevice != 0 || st.Mode().IsRegular() {
			return errors.New("SSH authorization requires a private pipe")
		}
	}
	return v.issueLease(ctx, os.Stdin, os.Stdout)
}

func parseLease(data []byte, req leaseRequest) (Account, error) {
	var l accessLease
	if len(data) > 65536 || json.Unmarshal(data, &l) != nil || l.Nonce != req.Nonce || l.Alias != req.Alias || l.Access == "" || l.Identity == "" || l.Client == "" || l.Expires <= time.Now().Unix()+60 || (l.Provider != "" && l.Provider != "baidu") {
		return Account{}, errLease
	}
	return Account{Provider: l.Provider, AppName: l.AppName, Roots: l.Roots, Identity: l.Identity, Client: l.Client, Access: l.Access, Expires: l.Expires, ReadOnly: l.ReadOnly}, nil
}

func (v Vault) transferAccount(ctx context.Context, name string) (Account, error) {
	session, ok := ctx.Value(sshTarget{}).(*sessionAccount)
	if !ok {
		return v.Load(name)
	}
	if session.name != name || ctx.Err() != nil {
		return Account{}, errLease
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.x, nil
}
func fetchSSH(ctx context.Context, host, name string) (Account, error) {
	if !sshName.MatchString(host) {
		return Account{}, errors.New("use an SSH config host alias")
	}
	req := leaseRequest{Nonce: rand.Text(), Alias: name}
	data, _ := json.Marshal(req)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oClearAllForwardings=yes", "-oForwardAgent=no", "-oConnectTimeout=15", host, "exec ~/.local/bin/mpm-lease")
	cmd.Stdin = bytes.NewReader(append(data, '\n'))
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	raw, e := cmd.Output()
	if e != nil {
		return Account{}, errors.New("SSH authorization failed; check SSH host key, login, mpm-lease helper and remote alias")
	}
	defer clear(raw)
	return parseLease(raw, req)
}

func sshArgs(a []string) (string, []string, error) {
	if len(a) >= 4 && sshName.MatchString(a[1]) {
		switch a[2] {
		case "ls", "stat", "cp", "mkdir", "compare":
			return a[1], a[2:], nil
		case "session":
			if len(a) == 5 && (a[3] == "status" || a[3] == "close") {
				return a[1], a[2:], nil
			}
		case "storage":
			if len(a) == 4 {
				return a[1], a[2:], nil
			}
		}
	}
	return "", nil, errors.New("mpm --ssh HOST {ls|stat|cp|mkdir|storage|compare} ... (storage requires an alias); session status|close ALIAS")
}
