package codebox

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"
)

func writeInstanceStateFixture(t *testing.T, stateDir, instance string, names ...string) string {
	t.Helper()
	dir := InstanceStateDir(stateDir, instance)
	if err := os.MkdirAll(filepath.Join(dir, "guest-recovery-base"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{"reconcile.json", "bindings.json", "applied-guest-changes.json", "guest-recovery-base/file"}, names...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRemoveInstanceStateDeletesWholeFolder(t *testing.T) {
	stateDir := t.TempDir()
	dir := writeInstanceStateFixture(t, stateDir, "cb-demo-abcde", "recreate-backup-20261207-100000.000000000.patch")
	removed, err := RemoveInstanceState(stateDir, "cb-demo-abcde", false)
	if err != nil || !removed {
		t.Fatalf("RemoveInstanceState = %v, %v", removed, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("instance folder still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "instances")); err != nil {
		t.Fatalf("the instances root must survive: %v", err)
	}
}

func TestRemoveInstanceStateKeepsOnlyRegularAgentPatches(t *testing.T) {
	keptNames := []string{"recreate-backup-1.patch", guestChangesPatch, unappliedGuestChangesPatch}
	for _, linked := range keptNames {
		t.Run(linked, func(t *testing.T) {
			stateDir := t.TempDir()
			// One name of the kept set is a symlink, the others regular files.
			var regular []string
			for _, n := range keptNames {
				if n != linked {
					regular = append(regular, n)
				}
			}
			dir := writeInstanceStateFixture(t, stateDir, "cb-demo-abcde", append([]string{"recreate-backup-1.patch.bak", "other.patch"}, regular...)...)
			outside := filepath.Join(t.TempDir(), "outside.patch")
			if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			// A symlink named like a kept patch is not one: it goes as a link.
			if err := os.Symlink(outside, filepath.Join(dir, linked)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			patches, err := InstanceStateKeptPatches(stateDir, "cb-demo-abcde")
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, n := range regular {
				want = append(want, filepath.Join(dir, n))
			}
			sort.Strings(want)
			if !slices.Equal(patches, want) {
				t.Fatalf("patches = %v, want %v", patches, want)
			}
			if _, err := RemoveInstanceState(stateDir, "cb-demo-abcde", true); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			sort.Strings(regular)
			if !slices.Equal(names, regular) {
				t.Fatalf("remaining entries = %v, want only the regular patches %v", names, regular)
			}
			if data, err := os.ReadFile(outside); err != nil || string(data) != "keep" {
				t.Fatalf("symlink target was touched: %q, %v", data, err)
			}
		})
	}
}

func TestRemoveInstanceStateNeverFollowsSymlinks(t *testing.T) {
	t.Run("entry", func(t *testing.T) {
		stateDir := t.TempDir()
		dir := writeInstanceStateFixture(t, stateDir, "cb-demo-abcde")
		target := t.TempDir()
		victim := filepath.Join(target, "precious")
		if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := RemoveInstanceState(stateDir, "cb-demo-abcde", false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("instance folder still present: %v", err)
		}
		if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
			t.Fatalf("symlink target was touched: %q, %v", data, err)
		}
	})
	t.Run("instance folder", func(t *testing.T) {
		stateDir := t.TempDir()
		target := t.TempDir()
		victim := filepath.Join(target, "recreate-backup-1.patch")
		if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(stateDir, "instances"), 0o700); err != nil {
			t.Fatal(err)
		}
		link := InstanceStateDir(stateDir, "cb-demo-abcde")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if backups, err := InstanceStateKeptPatches(stateDir, "cb-demo-abcde"); err != nil || len(backups) != 0 {
			t.Fatalf("patches behind a symlinked folder must not be listed: %v, %v", backups, err)
		}
		for _, keep := range []bool{true, false} {
			if _, err := RemoveInstanceState(stateDir, "cb-demo-abcde", keep); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatalf("symlink still present: %v", err)
		}
		if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
			t.Fatalf("symlink target was touched: %q, %v", data, err)
		}
	})
}

func TestRemoveInstanceStateRejectsNamesOutsideInstances(t *testing.T) {
	stateDir := t.TempDir()
	sentinel := filepath.Join(stateDir, "instances", "other", "bindings.json")
	if err := os.MkdirAll(filepath.Dir(sentinel), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "../instances", "other/..", "a/b", `a\b`, "/abs"} {
		if _, err := RemoveInstanceState(stateDir, name, false); err == nil {
			t.Errorf("RemoveInstanceState(%q) accepted", name)
		}
		if _, err := InstanceStateKeptPatches(stateDir, name); err == nil {
			t.Errorf("InstanceStateKeptPatches(%q) accepted", name)
		}
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("state outside the named instance was touched: %v", err)
	}
}

func TestRemoveInstanceStateMissingFolder(t *testing.T) {
	removed, err := RemoveInstanceState(t.TempDir(), "cb-demo-abcde", true)
	if err != nil || removed {
		t.Fatalf("RemoveInstanceState = %v, %v", removed, err)
	}
}
