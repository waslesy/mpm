//go:build !no_google

package google

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/testutil"
	"net/http"
	"strings"
	"testing"
)

func TestNoSetupCommands(t *testing.T) {
	testutil.IsolateTransfers(t)
	for _, args := range [][]string{{"setup", "google"}, {"setup", "google", "--wizard", "main"}, {"setup", "google", "--test"}, {"setup", "google", "--open", "api"}, {"setup", "baidu"}} {
		if _, e := core.DriveCLI(args); e == nil {
			t.Fatal(args)
		}
	}
	if strings.Contains(core.DriveHelp(), "setup") || strings.Contains(core.DriveHelp(), "--wizard") {
		t.Fatal("obsolete help")
	}
	if _, e := core.DriveCLI([]string{"check", "missing"}); e == nil {
		t.Fatal("missing account should fail without starting authorization")
	}
}
func TestReadOnlyDriveCheck(t *testing.T) {
	for _, reply := range []string{"empty", "full", "denied"} {
		c := fake(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Error("unexpected write")
			}
			switch r.URL.Path {
			case "/drive/v3/about":
				fmt.Fprint(w, `{"user":{"permissionId":"mock"},"storageQuota":{"limit":"16106127360","usage":"45"}}`)
			case "/drive/v3/files":
				if r.URL.Query().Get("fields") != "files(id)" || r.URL.Query().Get("pageSize") != "1" {
					t.Error("excessive fields")
				}
				switch reply {
				case "denied":
					w.WriteHeader(403)
				case "empty":
					fmt.Fprint(w, `{"files":[]}`)
				default:
					fmt.Fprint(w, `{"files":[{"id":"private-file-id"}]}`)
				}
			default:
				t.Error("unexpected request")
			}
		})
		result, e := checkGoogle(t.Context(), "test", c.s)
		if reply == "denied" {
			if e == nil || result != nil {
				t.Fatal("false positive")
			}
			continue
		}
		b, _ := json.Marshal(result)
		if e != nil || !bytes.Contains(b, []byte(`"connected":true`)) || bytes.Contains(b, []byte("private-file-id")) || !bytes.Contains(b, []byte("16106127360")) {
			t.Fatal(e, string(b))
		}
	}
}

func TestNoCredentialCrossover(t *testing.T) {
	v := core.Vault(t.TempDir())
	if e := v.Save("bd", core.Account{Provider: "baidu", Client: "mock", Identity: "mock", Refresh: "mock"}); e != nil {
		t.Fatal(e)
	}
	if _, e := open(v, t.Context(), "bd"); e == nil {
		t.Fatal("Google credential crossover")
	}
	t.Setenv(core.GoogleClientEnv, "")
	if _, e := loginClient(v, ""); !errors.Is(e, noDesktopClient) {
		t.Fatal(e)
	}
}
