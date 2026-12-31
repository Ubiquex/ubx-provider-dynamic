package config

import (
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
)

// Some tests here have a login.
func TestMain(m *testing.M) { offline.Main(m) }
