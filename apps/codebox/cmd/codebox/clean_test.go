package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

const cleanTestInstance = "cb-demo-abcde"

// cleanBackend is a Microsandbox stand-in: Clean removes "the sandbox" and
// InstanceName names the state folder, as MicrosandboxRuntime does.
type cleanBackend struct {
	codebox.Backend
	cleanErr error
	cleaned  bool
}

func (b *cleanBackend) Clean(context.Context) error { b.cleaned = true; return b.cleanErr }
func (b *cleanBackend) InstanceName() string        { return cleanTestInstance }

// setupCleanState points the state root at a temp HOME and fills the instance
// folder the way a used project leaves it.
func setupCleanState(t *testing.T, withBackup bool) (dir, backup string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	dir = codebox.InstanceStateDir(codebox.DefaultStateDir(), cleanTestInstance)
	if err := os.MkdirAll(filepath.Join(dir, "guest-recovery-base"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reconcile.json", "bindings.json", "applied-guest-changes.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if withBackup {
		backup = filepath.Join(dir, "recreate-backup-20261207-100000.000000000.patch")
		if err := os.WriteFile(backup, []byte("diff"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, backup
}

func setCleanPrompt(t *testing.T, tty bool, answer bool) *int {
	t.Helper()
	asked := 0
	oldTTY, oldConfirm := cleanStateTTYFn, confirmDeletePatchesFn
	cleanStateTTYFn = func() bool { return tty }
	confirmDeletePatchesFn = func() (bool, error) { asked++; return answer, nil }
	t.Cleanup(func() { cleanStateTTYFn, confirmDeletePatchesFn = oldTTY, oldConfirm })
	return &asked
}

func runClean(t *testing.T, b codebox.Backend) (string, error) {
	t.Helper()
	d := codebox.NewDispatcherWith(codebox.Config{}, map[codebox.Runtime]codebox.Backend{codebox.RuntimeMicrosandbox: b})
	var err error
	out := captureStdout(t, func() { _, err = lifecycleCmd(d, codebox.RuntimeMicrosandbox, "clean", false) })
	return out, err
}

func TestCleanDeletesInstanceStateIncludingBindings(t *testing.T) {
	dir, _ := setupCleanState(t, false)
	asked := setCleanPrompt(t, true, false)
	if _, err := runClean(t, &cleanBackend{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("instance folder (bindings.json included) still present after clean: %v", err)
	}
	if *asked != 0 {
		t.Fatal("no backup: nothing to ask")
	}
}

func TestCleanWithoutTerminalKeepsBackupAndPrintsPath(t *testing.T) {
	dir, backup := setupCleanState(t, true)
	asked := setCleanPrompt(t, false, true)
	out, err := runClean(t, &cleanBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if *asked != 0 {
		t.Fatal("no terminal: clean must not prompt")
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup patch deleted without a terminal: %v", err)
	}
	if !strings.Contains(out, "Patchs conservés") || !strings.Contains(out, backup) {
		t.Fatalf("kept backup path not printed:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "bindings.json")); !os.IsNotExist(err) {
		t.Fatalf("bindings.json survived clean: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("only the backup must remain, got %d entries", len(entries))
	}
}

func TestCleanInTerminalAsksAboutBackups(t *testing.T) {
	t.Run("Non keeps the backup", func(t *testing.T) {
		dir, backup := setupCleanState(t, true)
		asked := setCleanPrompt(t, true, false)
		out, err := runClean(t, &cleanBackend{})
		if err != nil {
			t.Fatal(err)
		}
		if *asked != 1 {
			t.Fatalf("asked %d times, want 1", *asked)
		}
		if !strings.Contains(out, backup) {
			t.Fatalf("backup path not printed before deletion:\n%s", out)
		}
		if _, err := os.Stat(backup); err != nil {
			t.Fatalf("Non deleted the backup: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "reconcile.json")); !os.IsNotExist(err) {
			t.Fatalf("the rest of the state survived: %v", err)
		}
	})
	t.Run("Oui deletes everything", func(t *testing.T) {
		dir, backup := setupCleanState(t, true)
		asked := setCleanPrompt(t, true, true)
		out, err := runClean(t, &cleanBackend{})
		if err != nil {
			t.Fatal(err)
		}
		if *asked != 1 || !strings.Contains(out, backup) {
			t.Fatalf("asked=%d, output:\n%s", *asked, out)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("instance folder still present after Oui: %v", err)
		}
	})
}

func TestCleanKeepsStateWhenSandboxRemovalFails(t *testing.T) {
	dir, _ := setupCleanState(t, false)
	setCleanPrompt(t, true, true)
	want := errors.New("remove failed")
	if _, err := runClean(t, &cleanBackend{cleanErr: want}); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "bindings.json")); err != nil {
		t.Fatalf("state deleted although the sandbox was not: %v", err)
	}
}

// agent-vm shares the instance folder with Microsandbox but owns none of the
// reconcile or approval records: cleaning its VM must not delete the journal a
// still-existing Microsandbox sandbox of the same project relies on.
func TestCleanAgentVMKeepsSharedInstanceState(t *testing.T) {
	dir, _ := setupCleanState(t, false)
	setCleanPrompt(t, true, true)
	b := &cleanBackend{}
	d := codebox.NewDispatcherWith(codebox.Config{}, map[codebox.Runtime]codebox.Backend{codebox.RuntimeAgentVM: b})
	if _, err := lifecycleCmd(d, codebox.RuntimeAgentVM, "clean", false); err != nil {
		t.Fatal(err)
	}
	if !b.cleaned {
		t.Fatal("agent-vm Clean not called")
	}
	if _, err := os.Stat(filepath.Join(dir, "reconcile.json")); err != nil {
		t.Fatalf("agent-vm clean deleted Microsandbox state: %v", err)
	}
}

func TestCleanWithoutTerminalKeepsGuestChangePatches(t *testing.T) {
	dir, _ := setupCleanState(t, false)
	asked := setCleanPrompt(t, false, true)
	var patches []string
	for _, name := range []string{"unapplied-guest-changes.patch", "guest-changes.patch"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("diff"), 0o600); err != nil {
			t.Fatal(err)
		}
		patches = append(patches, p)
	}
	out, err := runClean(t, &cleanBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if *asked != 0 || !strings.Contains(out, "Patchs de l'agent trouvés") {
		t.Fatalf("asked=%d, output:\n%s", *asked, out)
	}
	for _, p := range patches {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s deleted without a terminal: %v", p, err)
		}
		if !strings.Contains(out, p) {
			t.Fatalf("kept patch path %s not printed:\n%s", p, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "bindings.json")); !os.IsNotExist(err) {
		t.Fatalf("bindings.json survived clean: %v", err)
	}
}
