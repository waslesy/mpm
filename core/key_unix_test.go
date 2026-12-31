//go:build !windows

package core

import (
	"github.com/waslesy/mpm/internal/testutil"
	"testing"
)

func TestMain(m *testing.M) { testutil.Main(m) }
