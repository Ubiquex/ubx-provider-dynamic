package main

import (
	"os"
	"testing"
)

// TestServe is the program itself, for TestPlace in internal/circle. That starts
// this test instead of the program, because only a test writes down which variables
// it reads (-test.testlogfile).
func TestServe(t *testing.T) {
	if os.Getenv("UBX_TEST_SERVE") == "" {
		t.Skip("TestPlace starts it")
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
}
