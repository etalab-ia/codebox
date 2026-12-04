package codebox

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// backendPasswordFile is the per-host file holding the OpenCode HTTP backend
// password, generated on first use instead of shipping a public default.
const backendPasswordFile = "backend-password"

// BackendPassword returns the per-host backend password for stateDir. On
// first use it generates one: 32 bytes from crypto/rand, hex-encoded (64
// characters), stored 0600 via an atomic write that also creates the state
// directory. A stored value wins on later calls; a blank file is replaced.
func BackendPassword(fs FS, stateDir string) (string, error) {
	path := filepath.Join(stateDir, backendPasswordFile)
	data, err := fs.ReadFile(path)
	if err == nil {
		if value := strings.TrimSpace(string(data)); value != "" {
			return value, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("lecture du mot de passe du backend %s : %w", path, err)
	}
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", fmt.Errorf("génération du mot de passe du backend : %w", err)
	}
	value := hex.EncodeToString(entropy[:])
	if err := atomicWrite(fs, path, []byte(value+"\n"), 0o600); err != nil {
		return "", err
	}
	return value, nil
}
