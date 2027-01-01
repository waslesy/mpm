package core

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSSHLeaseIsolation(t *testing.T) {
	v := Vault(t.TempDir())
	x := Account{Provider: "baidu", AppName: "demo", Client: "client-sentinel", Identity: "identity-sentinel", Refresh: "refresh-sentinel", Secret: "secret-sentinel", Roots: `["/demo"]`}
	if e := v.Save("bd", x); e != nil {
		t.Fatal(e)
	}
	old := StoragePlugins["baidu"]
	defer func() {
		if old == nil {
			delete(StoragePlugins, "baidu")
		} else {
			StoragePlugins["baidu"] = old
		}
	}()
	StoragePlugins["baidu"] = &StoragePlugin{Lease: func(context.Context, Vault, Account, string) (string, int64, error) {
		return "test-access", time.Now().Unix() + 600, nil
	}}
	req := leaseRequest{Nonce: strings.Repeat("a", 32), Alias: "bd"}
	in, _ := json.Marshal(req)
	var out bytes.Buffer
	if e := v.issueLease(t.Context(), bytes.NewReader(in), &out); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(out.String(), "sentinel") {
		t.Fatal("credential leaked")
	}
	got, e := parseLease(out.Bytes(), req)
	if e != nil || got.Secret != "" || got.Refresh != "" || got.Access != "test-access" || got.Roots != x.Roots || got.AppName != x.AppName || got.valid() {
		t.Fatal("invalid ephemeral account")
	}
	var l accessLease
	json.Unmarshal(out.Bytes(), &l)
	l.Expires = 1
	expired, _ := json.Marshal(l)
	for _, data := range [][]byte{nil, expired, bytes.Repeat([]byte("a"), 65537), append(out.Bytes(), '!')} {
		if _, e := parseLease(data, req); e == nil {
			t.Fatal("accepted invalid lease")
		}
	}
	req.Alias = "other"
	if _, e := parseLease(out.Bytes(), req); e == nil {
		t.Fatal("wrong account")
	}
	req.Alias = "bd"
	req.Nonce = "other"
	if _, e := parseLease(out.Bytes(), req); e == nil {
		t.Fatal("wrong request")
	}
}
func TestSSHArguments(t *testing.T) {
	for _, a := range [][]string{{"--ssh", "-oProxyCommand=x", "ls", "bd:/"}, {"--ssh", "host;sh", "ls", "bd:/"}, {"--ssh", "host", "unlink", "bd"}, {"--ssh", "host", "storage"}, {"--ssh", "host", "_ssh-lease", "bd"}} {
		if _, _, e := sshArgs(a); e == nil {
			t.Fatal("unsafe SSH request")
		}
	}
	host, args, e := sshArgs([]string{"--ssh", "my-host", "cp", "local file.bin", "bd:/"})
	if e != nil || host != "my-host" || args[1] != "local file.bin" {
		t.Fatal("bad SSH arguments")
	}
}
