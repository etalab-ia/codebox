package main

import (
	"context"
	"os"
	"testing"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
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
	// The setup key probe reads the real store (on macOS, `security` under a
	// temporary HOME opens a blocking keychain dialog): no test may reach it.
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool { return false }
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
