package dynserver

import (
	"os"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
)

// Some tests here have a login. Those of UBX_LIVE_VALIDATION fetch specs that
// everybody can read, and they run without the others.
func TestMain(m *testing.M) {
	if os.Getenv("UBX_LIVE_VALIDATION") != "" {
		os.Exit(m.Run())
	}
	offline.Main(m)
}
