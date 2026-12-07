package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// TestMainIsolatesHome guards ticket 744: the whole test run must write its
// state under a temporary HOME, never under the developer's real home.
func TestMainIsolatesHome(t *testing.T) {
	if testHome == "" {
		t.Fatal("testHome is empty: TestMain did not isolate HOME")
	}
	if got := os.Getenv("HOME"); got != testHome {
		t.Fatalf("HOME is not the temporary test home")
	}
	want := filepath.Join(testHome, ".local", "state", "codebox")
	if got := codebox.DefaultStateDir(); !strings.HasPrefix(got, want) {
		t.Fatalf("DefaultStateDir() escapes the temporary test home")
	}
}
