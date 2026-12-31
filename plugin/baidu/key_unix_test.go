//go:build !windows

package baidu

import (
	"github.com/waslesy/mpm/internal/testutil"
	"testing"
)

func TestMain(m *testing.M) { testutil.Main(m) }
