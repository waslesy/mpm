//go:build !windows

package google

import (
	"github.com/waslesy/mpm/internal/testutil"
	"testing"
)

func TestMain(m *testing.M) { testutil.Main(m) }
