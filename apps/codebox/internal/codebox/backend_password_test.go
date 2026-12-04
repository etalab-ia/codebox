package codebox

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
)

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestBackendPasswordGeneratedOnce(t *testing.T) {
	// The state dir does not exist yet: the first call must create it.
	dir := filepath.Join(t.TempDir(), "state")

	first, err := BackendPassword(DefaultFS, dir)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if !hex64.MatchString(first) {
		t.Fatalf("first value = %q, want 64 lowercase hex characters", first)
	}
	path := filepath.Join(dir, backendPasswordFile)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("mode = %o, want 0600", got)
		}
	}

	// The second call reads the stored value back.
	second, err := BackendPassword(DefaultFS, dir)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if second != first {
		t.Fatalf("second call = %q, want the stored value %q", second, first)
	}

	// A second state dir must not reuse the first host's value.
	otherDir := filepath.Join(t.TempDir(), "state")
	other, err := BackendPassword(DefaultFS, otherDir)
	if err != nil {
		t.Fatalf("other state dir: %v", err)
	}
	if other == first {
		t.Fatalf("a second state dir must get a different value")
	}
}

func TestBackendPasswordBlankFileReplaced(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, backendPasswordFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := BackendPassword(DefaultFS, dir)
	if err != nil {
		t.Fatalf("BackendPassword on a blank file: %v", err)
	}
	if !hex64.MatchString(got) {
		t.Fatalf("value = %q, want a freshly generated 64-hex value", got)
	}
}
