//go:build !linux

package offline

import "errors"

func again() (int, bool) {
	why = errors.New("only Linux has one")
	return 0, false
}

var caPEM []byte

func begin() error { return nil }

func goEnv(string) string { return "" }

// Tried is what a test tried to reach.
func Tried() []string { return nil }
