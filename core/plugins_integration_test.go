//go:build !no_google && !no_baidu

package core_test

import (
	"github.com/waslesy/mpm/core"
	_ "github.com/waslesy/mpm/plugin/baidu"
	_ "github.com/waslesy/mpm/plugin/google"
	"testing"
)

func TestBuiltinPlugins(t *testing.T) {
	for _, id := range []string{"google", "baidu"} {
		if core.PluginEnabled(id) && core.StoragePlugins[id] == nil {
			t.Fatalf("missing %s", id)
		}
	}
}
