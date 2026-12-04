package codebox

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func updateFixture(t *testing.T, ids ...string) (string, ProjectManifest, Lockfile) {
	t.Helper()
	root := t.TempDir()
	setID := strings.Repeat("a", 32)
	manifest := ProjectManifest{DependencySetID: setID, Skills: append([]string(nil), ids...)}
	lock := Lockfile{DependencySetID: setID, Entries: map[string]string{}}
	lock.Skills = make(map[string]SkillLock, len(ids))
	for i, id := range ids {
		lock.Skills[id] = SkillLock{Repository: projectSkillsRepository, Revision: projectSkillsRevision, SHA256: strings.Repeat(string(rune('b'+i)), 64)}
	}
	if err := WriteProjectManifest(DefaultFS, ProjectManifestPath(root), manifest); err != nil {
		t.Fatal(err)
	}
	if err := WriteLockfile(DefaultFS, ProjectLockPath(root), lock); err != nil {
		t.Fatal(err)
	}
	instructions, err := MergeManagedInstructions("User-authored policy.\n", ids, lock.Skills, RuntimeMicrosandbox)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(instructions), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, manifest, lock
}

func TestRecoverProjectUpdateRollsBackSplitPair(t *testing.T) {
	root, _, _ := updateFixture(t, "official/rgaa")
	oldManifest := readFileForTest(t, ProjectManifestPath(root))
	oldLock := readFileForTest(t, ProjectLockPath(root))
	oldAgents := readFileForTest(t, filepath.Join(root, "AGENTS.md"))
	plan := pendingUpdateForTest(t, root, strings.Repeat("c", 40))
	writeUpdateJournalForTest(t, root, plan)
	if err := atomicWrite(DefaultFS, ProjectManifestPath(root), plan.newManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecoverProjectUpdate(DefaultFS, root); err != nil {
		t.Fatal(err)
	}
	if !equalBytes(oldManifest, readFileForTest(t, ProjectManifestPath(root))) || !equalBytes(oldLock, readFileForTest(t, ProjectLockPath(root))) || !equalBytes(oldAgents, readFileForTest(t, filepath.Join(root, "AGENTS.md"))) {
		t.Fatal("recovery did not restore the old manifest/lock/rules pair")
	}
	if _, err := os.Stat(ProjectUpdateJournalPath(root)); !os.IsNotExist(err) {
		t.Fatalf("rollback left a journal: %v", err)
	}
}

func TestRecoverProjectUpdateRefusesUnknownManifestOrLockEdits(t *testing.T) {
	for _, name := range []string{"manifest", "lockfile"} {
		t.Run(name, func(t *testing.T) {
			root, _, _ := updateFixture(t, "official/rgaa")
			plan := pendingUpdateForTest(t, root, strings.Repeat("c", 40))
			writeUpdateJournalForTest(t, root, plan)
			path := ProjectManifestPath(root)
			if name == "lockfile" {
				path = ProjectLockPath(root)
			}
			changed := append(readFileForTest(t, path), []byte(" \n")...)
			if err := atomicWrite(DefaultFS, path, changed, 0o644); err != nil {
				t.Fatal(err)
			}
			manifestBefore := readFileForTest(t, ProjectManifestPath(root))
			lockBefore := readFileForTest(t, ProjectLockPath(root))
			if err := RecoverProjectUpdate(DefaultFS, root); err == nil || !strings.Contains(err.Error(), "non enregistrés dans le journal") {
				t.Fatalf("recovery error = %v, want refusal for unknown %s bytes", err, name)
			}
			if !equalBytes(manifestBefore, readFileForTest(t, ProjectManifestPath(root))) || !equalBytes(lockBefore, readFileForTest(t, ProjectLockPath(root))) {
				t.Fatalf("recovery overwrote user-edited %s", name)
			}
			if _, err := os.Stat(ProjectUpdateJournalPath(root)); err != nil {
				t.Fatalf("recovery removed the journal after refusing unknown bytes: %v", err)
			}
		})
	}
}

func TestRecoverProjectUpdateReportsMissingManagedFile(t *testing.T) {
	for _, name := range []string{"manifest", "lockfile"} {
		t.Run(name, func(t *testing.T) {
			root, _, _ := updateFixture(t, "official/rgaa")
			plan := pendingUpdateForTest(t, root, strings.Repeat("c", 40))
			writeUpdateJournalForTest(t, root, plan)
			path := ProjectManifestPath(root)
			if name == "lockfile" {
				path = ProjectLockPath(root)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			err := RecoverProjectUpdate(DefaultFS, root)
			if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), ProjectUpdateJournalPath(root)) {
				t.Fatalf("recovery error = %v; want wrapped missing-file error naming journal", err)
			}
			if _, err := os.Stat(ProjectUpdateJournalPath(root)); err != nil {
				t.Fatalf("recovery removed journal after refusing a missing file: %v", err)
			}
		})
	}
}

func TestRecoverProjectUpdatePreservesManifestReadError(t *testing.T) {
	root, _, _ := updateFixture(t, "official/rgaa")
	plan := pendingUpdateForTest(t, root, strings.Repeat("c", 40))
	writeUpdateJournalForTest(t, root, plan)
	readErr := errors.New("injected manifest read failure")
	fs := failUpdateReadPathFS{FS: DefaultFS, Path: ProjectManifestPath(root), Err: readErr}
	err := RecoverProjectUpdate(&fs, root)
	if !errors.Is(err, readErr) {
		t.Fatalf("recovery error = %v; want wrapped read error", err)
	}
}

func TestRecoverProjectUpdateWithoutJournalDoesNotMutateCheckout(t *testing.T) {
	root := t.TempDir()
	if err := RecoverProjectUpdate(DefaultFS, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ProjectStateDir(root)); !os.IsNotExist(err) {
		t.Fatalf("recovery created project state without a journal: %v", err)
	}
}

func TestRecoverProjectUpdateFinishesCommittedPairWithoutStoringUserInstructions(t *testing.T) {
	root, _, _ := updateFixture(t, "official/rgaa")
	plan := pendingUpdateForTest(t, root, strings.Repeat("c", 40))
	writeUpdateJournalForTest(t, root, plan)
	if err := atomicWrite(DefaultFS, ProjectManifestPath(root), plan.newManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(DefaultFS, ProjectLockPath(root), plan.newLock, 0o644); err != nil {
		t.Fatal(err)
	}
	journal := readFileForTest(t, ProjectUpdateJournalPath(root))
	if strings.Contains(string(journal), "User-authored policy") {
		t.Fatal("journal copied user-authored AGENTS.md bytes")
	}
	if err := RecoverProjectUpdate(DefaultFS, root); err != nil {
		t.Fatal(err)
	}
	agents := string(readFileForTest(t, filepath.Join(root, "AGENTS.md")))
	if !strings.Contains(agents, "User-authored policy.") || !strings.Contains(agents, strings.Repeat("c", 40)) {
		t.Fatalf("recovery did not finish the managed rules update: %q", agents)
	}
}

func TestRecoverRollbackPreservesAGENTSCreatedByUserAfterCrash(t *testing.T) {
	root, _, _ := updateFixture(t, "official/rgaa")
	if err := os.Remove(filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	plan := pendingUpdateForTest(t, root, strings.Repeat("c", 40))
	if plan.instructionsExisted {
		t.Fatal("fixture unexpectedly had AGENTS.md")
	}
	writeUpdateJournalForTest(t, root, plan)
	if err := atomicWrite(DefaultFS, ProjectManifestPath(root), plan.newManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	const userText = "New user policy written while recovery was pending.\n"
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(userText), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecoverProjectUpdate(DefaultFS, root); err != nil {
		t.Fatal(err)
	}
	got := string(readFileForTest(t, filepath.Join(root, "AGENTS.md")))
	if !strings.Contains(got, userText) || !strings.Contains(got, projectSkillsRevision) {
		t.Fatalf("recovery lost user content or old managed rules: %q", got)
	}
}

func TestProjectUpdateLockUsesHostStateAndSerializesActions(t *testing.T) {
	root := t.TempDir()
	lock := &ProjectLock{Path: projectUpdateLockPath(root), FS: DefaultFS}
	release, err := lock.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()
	started := make(chan struct{}, 1)
	finished := make(chan error, 1)
	go func() {
		finished <- withProjectUpdateLock(DefaultFS, root, func() error {
			started <- struct{}{}
			return nil
		})
	}()
	select {
	case <-started:
		t.Fatal("second project update entered while the first held the host-state lock")
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := os.Stat(ProjectStateDir(root)); !os.IsNotExist(err) {
		t.Fatalf("lock created a directory inside the project checkout: %v", err)
	}
	release()
	released = true
	// The property under test is that the second update proceeds once the
	// lock is free, not that it does so within any particular latency: a
	// tight deadline here encoded one runner's speed and flaked on loaded
	// Windows CI (observed at the 1s mark). Generous ceiling, fast path.
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("second update failed after the lock was released: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("second update did not proceed after the host-state lock was released")
	}
	select {
	case <-started:
	default:
		t.Fatal("second update callback never ran")
	}
	if err := RecoverProjectUpdate(DefaultFS, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ProjectStateDir(root)); !os.IsNotExist(err) {
		t.Fatalf("journal-free recovery created project state: %v", err)
	}
}

func TestLoadProjectSkillStateRejectsMismatchedDependencySet(t *testing.T) {
	root := t.TempDir()
	manifest := ProjectManifest{DependencySetID: strings.Repeat("a", 32)}
	lock := Lockfile{DependencySetID: strings.Repeat("b", 32)}
	if err := WriteProjectManifest(DefaultFS, ProjectManifestPath(root), manifest); err != nil {
		t.Fatal(err)
	}
	if err := WriteLockfile(DefaultFS, ProjectLockPath(root), lock); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := LoadProjectSkillState(DefaultFS, root, t.TempDir(), "cb-update-test"); err == nil || !strings.Contains(err.Error(), "ensembles de dépendances différents") {
		t.Fatalf("LoadProjectSkillState error = %v, want mismatched-pair rejection", err)
	}
}

func TestUpdateJournalPairRejectsSecretFields(t *testing.T) {
	id := strings.Repeat("a", 32)
	manifest, err := json.Marshal(ProjectManifest{SchemaVersion: projectManifestSchemaVersion, DependencySetID: id})
	if err != nil {
		t.Fatal(err)
	}
	lock := []byte(`{"schemaVersion":3,"dependencySetId":"` + id + `","entries":{},"token":"ghp_literal"}`)
	if _, _, err := validateUpdateJournalPair(manifest, lock); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("validateUpdateJournalPair error = %v, want secret-field rejection", err)
	}
}

type pendingUpdate struct {
	oldManifest, oldLock, newManifest, newLock, newInstructions []byte
	instructionsExisted                                         bool
}

// pendingUpdateForTest builds the journal content of an update to revision
// without the removed planner: every selected skill gets a fresh pin and a new
// dependency set ID, exactly as the update command used to write them.
func pendingUpdateForTest(t *testing.T, root, revision string) pendingUpdate {
	t.Helper()
	p := pendingUpdate{}
	p.oldManifest = readFileForTest(t, ProjectManifestPath(root))
	p.oldLock = readFileForTest(t, ProjectLockPath(root))
	manifest, err := ReadProjectManifest(DefaultFS, ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := ReadLockfile(DefaultFS, ProjectLockPath(root))
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range manifest.Skills {
		if lock.Skills == nil {
			lock.Skills = make(map[string]SkillLock)
		}
		lock.Skills[id] = SkillLock{Repository: projectSkillsRepository, Revision: revision, SHA256: strings.Repeat(string(rune('d'+i)), 64)}
	}
	setID, err := newDependencySetID()
	if err != nil {
		t.Fatal(err)
	}
	manifest.DependencySetID, manifest.SchemaVersion = setID, projectManifestSchemaVersion
	lock.DependencySetID, lock.SchemaVersion = setID, lockfileSchemaVersion
	p.newManifest = marshalPendingJSON(t, manifest)
	p.newLock = marshalPendingJSON(t, lock)
	agentsPath := filepath.Join(root, "AGENTS.md")
	oldAgents, readErr := os.ReadFile(agentsPath)
	p.instructionsExisted = readErr == nil
	updated, err := MergeManagedInstructions(string(oldAgents), manifest.Skills, lock.Skills, managedInstructionRuntime(manifest.Runtime))
	if err != nil {
		t.Fatal(err)
	}
	p.newInstructions = []byte(updated)
	return p
}

func marshalPendingJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func writeUpdateJournalForTest(t *testing.T, root string, p pendingUpdate) {
	t.Helper()
	data, err := json.Marshal(projectUpdateJournal{
		SchemaVersion: 1, OldManifest: p.oldManifest, OldLock: p.oldLock,
		NewManifest: p.newManifest, NewLock: p.newLock,
		NewInstructionsHash: fmt.Sprintf("%x", sha256.Sum256(p.newInstructions)),
		InstructionsExisted: p.instructionsExisted,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(DefaultFS, ProjectUpdateJournalPath(root), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

type failUpdateReadPathFS struct {
	FS
	Path string
	Err  error
}

func (f *failUpdateReadPathFS) ReadFile(path string) ([]byte, error) {
	if path == f.Path {
		return nil, f.Err
	}
	return f.FS.ReadFile(path)
}
