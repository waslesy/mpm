package core

import (
	"github.com/waslesy/mpm/internal/testutil"
	"path/filepath"
	"testing"
)

func TestRemoveArguments(t *testing.T) {
	for _, a := range [][]string{{"remove"}, {"remove", "aa:/"}, {"remove", "aa:id:77"}, {"remove", "aa:/dir/"}, {"remove", "aa:/../x"}, {"remove", "aa:/x", "--confirm", "bb:id:77"}, {"remove", "aa:/x", "--confirm", "aa:/x"}, {"remove", "aa:/x", "--confirm"}, {"remove", "aa:/x", "--all", "aa:id:77"}} {
		if _, err := ParseFileRequest(a); err == nil {
			t.Fatal(a)
		}
	}
	cfg := testutil.IsolateTransfers(t)
	v := Vault(filepath.Join(cfg, ConfigNamespace, "drive"))
	if err := v.Save("aa", Account{Client: "mock", Identity: "one", Refresh: "mock", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := DriveCLI([]string{"remove", "aa:/x", "--confirm", "aa:id:77"}); err == nil || err.Error() != "account is read-only" {
		t.Fatal(err)
	}
}
