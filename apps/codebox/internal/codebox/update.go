package codebox

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const projectUpdateJournalName = "update-journal.json"

type projectUpdateJournal struct {
	SchemaVersion       int    `json:"schemaVersion"`
	OldManifest         []byte `json:"oldManifest"`
	OldLock             []byte `json:"oldLock"`
	NewManifest         []byte `json:"newManifest"`
	NewLock             []byte `json:"newLock"`
	NewInstructionsHash string `json:"newInstructionsHash,omitempty"`
	InstructionsExisted bool   `json:"instructionsExisted,omitempty"`
}

var projectUpdateStateDirFn = DefaultStateDir

// ProjectUpdateJournalPath returns the crash-recovery journal path.
func ProjectUpdateJournalPath(root string) string {
	return filepath.Join(ProjectStateDir(root), projectUpdateJournalName)
}

// RecoverProjectUpdate completes a fully written pair or restores the
// previous pair if the update stopped between files. It is safe to call before
// every project launch.
func RecoverProjectUpdate(fs FS, root string) error {
	return withProjectUpdateLock(fs, root, func() error { return recoverProjectUpdateLocked(fs, root) })
}

func recoverProjectUpdateLocked(fs FS, root string) error {
	_, err := recoverProjectUpdateLockedResult(fs, root)
	return err
}

func recoverProjectUpdateLockedResult(fs FS, root string) (bool, error) {
	journalPath := ProjectUpdateJournalPath(root)
	data, err := fs.ReadFile(journalPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if err := ensureProjectStateDirectory(root); err != nil {
		return false, err
	}
	if err := ensureRegularManagedFile(journalPath); err != nil {
		return false, err
	}
	var journal projectUpdateJournal
	if err := json.Unmarshal(data, &journal); err != nil || journal.SchemaVersion != 1 || len(journal.OldManifest) == 0 || len(journal.OldLock) == 0 || len(journal.NewManifest) == 0 || len(journal.NewLock) == 0 {
		return false, fmt.Errorf("le journal de mise à jour du projet %s est invalide ; refus de lancer", journalPath)
	}
	if _, _, err := validateUpdateJournalPair(journal.OldManifest, journal.OldLock); err != nil {
		return false, fmt.Errorf("le journal de mise à jour du projet %s a une paire précédente invalide : %w", journalPath, err)
	}
	if _, _, err := validateUpdateJournalPair(journal.NewManifest, journal.NewLock); err != nil {
		return false, fmt.Errorf("le journal de mise à jour du projet %s a une paire proposée invalide : %w", journalPath, err)
	}
	manifestPath, lockPath := ProjectManifestPath(root), ProjectLockPath(root)
	if err := ensureRegularManagedFile(manifestPath); err != nil {
		return false, err
	}
	if err := ensureRegularManagedFile(lockPath); err != nil {
		return false, err
	}
	currentManifest, mErr := fs.ReadFile(manifestPath)
	currentLock, lErr := fs.ReadFile(lockPath)
	if mErr != nil {
		return false, fmt.Errorf("lecture du manifeste de projet actuel pendant la récupération du journal %s : %w", journalPath, mErr)
	}
	if !equalBytes(currentManifest, journal.OldManifest) && !equalBytes(currentManifest, journal.NewManifest) {
		return false, fmt.Errorf("le manifeste de projet %s contient des octets non enregistrés dans le journal en attente %s ; refus de la récupération", manifestPath, journalPath)
	}
	if lErr != nil {
		return false, fmt.Errorf("lecture du fichier de verrouillage du projet actuel pendant la récupération du journal %s : %w", journalPath, lErr)
	}
	if !equalBytes(currentLock, journal.OldLock) && !equalBytes(currentLock, journal.NewLock) {
		return false, fmt.Errorf("le fichier de verrouillage du projet %s contient des octets non enregistrés dans le journal en attente %s ; refus de la récupération", lockPath, journalPath)
	}
	rollForward := mErr == nil && lErr == nil && equalBytes(currentManifest, journal.NewManifest) && equalBytes(currentLock, journal.NewLock)
	chosenManifest, chosenLock := journal.OldManifest, journal.OldLock
	if rollForward {
		chosenManifest, chosenLock = journal.NewManifest, journal.NewLock
	}
	if err := atomicWrite(fs, manifestPath, chosenManifest, 0o644); err != nil {
		return false, fmt.Errorf("récupération du manifeste de projet : %w", err)
	}
	if err := atomicWrite(fs, lockPath, chosenLock, 0o644); err != nil {
		return false, fmt.Errorf("récupération du fichier de verrouillage du projet : %w", err)
	}
	manifest, lock, err := validateUpdateJournalPair(chosenManifest, chosenLock)
	if err != nil {
		return false, fmt.Errorf("récupération de la paire de dépendances du projet : %w", err)
	}
	if len(manifest.Skills) > 0 || journal.InstructionsExisted {
		instructionsPath := filepath.Join(root, "AGENTS.md")
		if !rollForward && !journal.InstructionsExisted {
			current, readErr := fs.ReadFile(instructionsPath)
			if os.IsNotExist(readErr) {
				// The update had not created the file.
			} else if readErr != nil {
				return false, fmt.Errorf("lecture des instructions gérées pendant la récupération : %w", readErr)
			} else if fmt.Sprintf("%x", sha256.Sum256(current)) == journal.NewInstructionsHash {
				if err := fs.Remove(instructionsPath); err != nil && !os.IsNotExist(err) {
					return false, fmt.Errorf("restauration des instructions gérées : %w", err)
				}
			} else if len(manifest.Skills) > 0 {
				updated, mergeErr := MergeManagedInstructions(string(current), manifest.Skills, lock.Skills, managedInstructionRuntime(manifest.Runtime))
				if mergeErr != nil {
					return false, fmt.Errorf("récupération des instructions gérées : %w", mergeErr)
				}
				if err := atomicWrite(fs, instructionsPath, []byte(updated), 0o644); err != nil {
					return false, fmt.Errorf("récupération des instructions gérées : %w", err)
				}
			}
		} else if len(manifest.Skills) > 0 {
			current, readErr := fs.ReadFile(instructionsPath)
			if readErr != nil && !os.IsNotExist(readErr) {
				return false, fmt.Errorf("lecture des instructions gérées pendant la récupération : %w", readErr)
			}
			if os.IsNotExist(readErr) && journal.InstructionsExisted {
				return false, errors.New("AGENTS.md a disparu pendant la récupération de la mise à jour du projet ; refus de le remplacer")
			}
			updated, mergeErr := MergeManagedInstructions(string(current), manifest.Skills, lock.Skills, managedInstructionRuntime(manifest.Runtime))
			if mergeErr != nil {
				return false, fmt.Errorf("récupération des instructions gérées : %w", mergeErr)
			}
			if err := atomicWrite(fs, instructionsPath, []byte(updated), 0o644); err != nil {
				return false, fmt.Errorf("récupération des instructions gérées : %w", err)
			}
		}
	}
	if err := fs.Remove(journalPath); err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("suppression du journal de mise à jour du projet récupéré : %w", err)
	}
	return rollForward, nil
}

func validateUpdateJournalPair(manifestData, lockData []byte) (ProjectManifest, Lockfile, error) {
	var manifestRaw map[string]any
	if err := json.Unmarshal(manifestData, &manifestRaw); err != nil {
		return ProjectManifest{}, Lockfile{}, fmt.Errorf("JSON du manifeste de projet invalide : %w", err)
	}
	if err := checkNoSecretFields("manifeste de projet", manifestRaw); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	var lockRaw map[string]any
	if err := json.Unmarshal(lockData, &lockRaw); err != nil {
		return ProjectManifest{}, Lockfile{}, fmt.Errorf("JSON du fichier de verrouillage du projet invalide : %w", err)
	}
	if err := checkNoSecretFields("fichier de verrouillage du projet", lockRaw); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	var manifest ProjectManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	if err := checkSchemaVersion("manifeste de projet", manifest.SchemaVersion, maxSupportedManifestSchema); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	var lock Lockfile
	if err := json.Unmarshal(lockData, &lock); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	if err := checkSchemaVersion("fichier de verrouillage du projet", lock.SchemaVersion, maxSupportedLockfileSchema); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	if err := ValidateDependencySet(manifest, lock); err != nil {
		return ProjectManifest{}, Lockfile{}, err
	}
	return manifest, lock, nil
}

func withProjectUpdateLock(fs FS, root string, action func() error) error {
	lock := &ProjectLock{Path: projectUpdateLockPath(root), FS: fs}
	release, err := lock.Acquire()
	if err != nil {
		return fmt.Errorf("acquisition du verrou de mise à jour du projet : %w", err)
	}
	defer release()
	return action()
}

func projectUpdateLockPath(root string) string {
	instance := InstanceName(root, filepath.Base(root))
	return filepath.Join(InstanceStateDir(projectUpdateStateDirFn(), instance), "project-update.lock")
}

func ensureRegularManagedFile(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s n'est pas un fichier régulier ; refus de la mise à jour du projet", path)
	}
	return nil
}

func ensureProjectStateDirectory(root string) error {
	dir := ProjectStateDir(root)
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s n'est pas un dossier d'état de projet régulier", dir)
	}
	return nil
}

func newDependencySetID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func isUpdateID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
