package main

import (
	"path/filepath"
	"testing"
)

func TestRemoveArguments(t *testing.T) {
	for _, a := range [][]string{{"remove"}, {"remove", "aa:/"}, {"remove", "aa:id:77"}, {"remove", "aa:/dir/"}, {"remove", "aa:/../x"}, {"remove", "aa:/x", "--confirm", "bb:id:77"}, {"remove", "aa:/x", "--confirm", "aa:/x"}, {"remove", "aa:/x", "--confirm"}, {"remove", "aa:/x", "--all", "aa:id:77"}} {
		if _, err := parseFileRequest(a); err == nil {
			t.Fatal(a)
		}
	}
	cfg := isolateTransfers(t)
	v := vault(filepath.Join(cfg, configNamespace, "drive"))
	if err := v.save("aa", account{Client: "mock", Identity: "one", Refresh: "mock", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := driveCLI([]string{"remove", "aa:/x", "--confirm", "aa:id:77"}); err == nil || err.Error() != "account is read-only" {
		t.Fatal(err)
	}
}
