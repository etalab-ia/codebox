package codebox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultStateDir returns the host state directory shared by the backends:
// ~/.local/state/codebox.
func DefaultStateDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "state", "codebox")
	}
	return filepath.Join(".local", "state", "codebox")
}

// InstanceStateDir is the per-instance host state directory: logs, staged
// files and other instance-scoped artifacts live under it so two projects
// never share state. instance is the project-derived instance name (P05).
func InstanceStateDir(stateDir, instance string) string {
	return filepath.Join(stateDir, "instances", instance)
}

// Agent-work patches written into the instance state directory. They hold
// guest changes not yet applied to the host, so `codebox clean` never deletes
// them without asking (#778).
const (
	// recreateBackupPattern: automatic backups before a launch-time
	// recreation (cmd/codebox launchRecreateBackupPath).
	recreateBackupPattern = "recreate-backup-*.patch"
	// unappliedGuestChangesPatch: PreserveUnappliedPatches output.
	unappliedGuestChangesPatch = "unapplied-guest-changes.patch"
	// guestChangesPatch: default output of the guest-changes export.
	guestChangesPatch = "guest-changes.patch"
)

// checkedInstanceStateDir returns the instance state directory, refusing any
// instance name that could resolve outside <stateDir>/instances/ or onto it.
// It guards every deletion of instance state: an empty name would otherwise
// name the directory that holds every project's state.
func checkedInstanceStateDir(stateDir, instance string) (string, error) {
	root := filepath.Clean(filepath.Join(stateDir, "instances"))
	if instance == "" || instance == "." || instance == ".." ||
		strings.ContainsAny(instance, `/\`) || filepath.Base(instance) != instance ||
		filepath.VolumeName(instance) != "" {
		return "", fmt.Errorf("nom d'instance invalide %q : refus de supprimer un état local hors de %s", instance, root)
	}
	dir := InstanceStateDir(stateDir, instance)
	if dir == root || filepath.Dir(dir) != root {
		return "", fmt.Errorf("nom d'instance invalide %q : refus de supprimer un état local hors de %s", instance, root)
	}
	return dir, nil
}

// InstanceStateKeptPatches lists the agent-work patches in the instance state
// directory. Only regular files directly in a real directory count: a
// symlinked directory or a symlink named like a patch is not one of ours, and
// listing it would print (and keep) something codebox never wrote.
func InstanceStateKeptPatches(stateDir, instance string) ([]string, error) {
	dir, err := checkedInstanceStateDir(stateDir, instance)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var patches []string
	for _, e := range entries {
		if isKeptPatch(e) {
			patches = append(patches, filepath.Join(dir, e.Name()))
		}
	}
	return patches, nil
}

// isKeptPatch matches by exact name or pattern on a regular file:
// DirEntry.Type comes from Lstat semantics, so a symlink named like a patch is
// not one.
func isKeptPatch(e os.DirEntry) bool {
	name := e.Name()
	matched, _ := filepath.Match(recreateBackupPattern, name)
	matched = matched || name == unappliedGuestChangesPatch || name == guestChangesPatch
	return matched && e.Type().IsRegular()
}

// RemoveInstanceState deletes the per-instance host state (reconcile journal,
// binding approvals, recovery base...), so a later project that derives the
// same instance name starts from nothing (#778). With keepPatches, the
// agent-work patches stay and everything else goes. It reports whether
// there was anything to remove.
//
// Symlinks are removed, never followed: the instance directory itself is
// checked with Lstat, and os.RemoveAll unlinks the symlinks it meets instead
// of descending into their targets.
func RemoveInstanceState(stateDir, instance string, keepPatches bool) (bool, error) {
	dir, err := checkedInstanceStateDir(stateDir, instance)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		// A symlink (or a stray file) in place of the directory: remove the
		// link itself, never its target, which is not codebox state.
		return true, os.Remove(dir)
	}
	if !keepPatches {
		return true, os.RemoveAll(dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true, err
	}
	kept := false
	for _, e := range entries {
		if isKeptPatch(e) {
			kept = true
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return true, err
		}
	}
	if !kept {
		return true, os.Remove(dir)
	}
	return true, nil
}

// ProjectRegistryPath is the host path of the project -> instance registry
// (P05). It lives outside any workspace.
func ProjectRegistryPath(stateDir string) string {
	return filepath.Join(stateDir, "projects.json")
}

// SetupLockPath is the host path of the per-instance setup lock (P05). It is
// distinct from the project lockfile (resolve.go ProjectLockPath), which is
// the configuration lock inside the project.
func SetupLockPath(stateDir, instance string) string {
	return filepath.Join(InstanceStateDir(stateDir, instance), "setup.lock")
}

// LegacyInstanceLogPath returns the pre-P06 log path for a runtime, used
// when a backend operates on the legacy singleton instance so existing logs
// keep appending where they always did.
func LegacyInstanceLogPath(stateDir, runtime string) string {
	return filepath.Join(stateDir, runtime+".log")
}

// LegacyInstanceStageDir is the pre-P06 stage directory for a runtime, used
// when a backend operates on the legacy singleton instance.
func LegacyInstanceStageDir(stateDir, runtime string) string {
	return filepath.Join(stateDir, runtime)
}

// AgentVMStageDir holds the agent-vm backend's staged files (the secrets env
// pushed into the guest). It never contains the checkout or its .env.
func AgentVMStageDir(stateDir string) string {
	return filepath.Join(stateDir, "agent-vm")
}

// AgentVMLogPath is the host log for the agent-vm backend.
func AgentVMLogPath(stateDir string) string {
	return filepath.Join(stateDir, "agent-vm.log")
}

// AgentVMTemplateMarkerPath is the completion marker for a codebox-built
// base template. It is written on the host only after provisioning and the
// final stop succeed, so its presence distinguishes a finished template from
// one left behind by an interrupted build. A marker is needed in addition to
// the in-guest checks because a killed process cannot run its own rollback.
func AgentVMTemplateMarkerPath(stateDir, template string) string {
	return filepath.Join(stateDir, "agent-vm-template-"+safeFileName(template)+".ready")
}

// safeFileName reduces a name to characters safe in a filename, so an unusual
// AGENT_VM_TEMPLATE value cannot escape the state directory or collide with
// another marker.
func safeFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "template"
	}
	return b.String()
}
