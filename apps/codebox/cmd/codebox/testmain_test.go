package main

import (
	"os"
	"testing"
)

// testHome is the temporary HOME used for the whole test run (ticket 744),
// so no test can write into the developer's real ~/.local/state/codebox.
var testHome string

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "codebox-test-home-")
	if err != nil {
		panic(err)
	}
	testHome = home
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
