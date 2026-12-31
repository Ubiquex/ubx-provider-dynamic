package circle

import (
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
)

// The circle talks to stand-ins on this machine, and some of its tests have a login.
func TestMain(m *testing.M) { offline.Main(m) }
