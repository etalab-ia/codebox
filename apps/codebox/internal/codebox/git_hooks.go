package codebox

import (
	"sort"
	"strings"
)

// guestGitHooksDir is where the git-hooks asset installs the codebox hook
// wrappers in the guest. It is also the core.hooksPath value the git
// environment configuration points every guest git invocation at.
const guestGitHooksDir = "/etc/codebox/git-hooks"

// gitHooksScript installs the guest git hooks (assets/git-hooks.sh). It is
// concatenated into the guest start scripts and, for agent-vm, run once per
// start through sudo, so it stays root-agnostic and never exits on its own.
var gitHooksScript = mustAsset("git-hooks.sh")

// sortedEnvKeys returns the map keys in a stable order, so the guest
// environment and argv never vary from one start to the next.
func sortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// codeboxTrailerEnv builds the three CODEBOX_TRAILER_* values the git-hooks
// asset stamps on every guest commit. They are not secrets: the version of
// the running binary, the harness display name, and the launch model
// selection kept in provider/model-id form, as the issue says.
func codeboxTrailerEnv(cfg Config, overlay ManagedOverlay) map[string]string {
	harness := cfg.EffectiveHarness()
	return map[string]string{
		"CODEBOX_TRAILER_VERSION": cfg.CodeboxVersion,
		"CODEBOX_TRAILER_AGENT":   harness.DisplayName(),
		"CODEBOX_TRAILER_MODEL":   launchModelSelection(harness, overlay),
	}
}

// launchModelSelection resolves the model the guest launches with, in the
// provider/model-id form the trailers keep. Pi applies its own defaults, so
// its effective overlay is the Pi one.
func launchModelSelection(harness Harness, overlay ManagedOverlay) string {
	if harness == HarnessPi {
		return strings.TrimSpace(piEffectiveOverlay(overlay).Model)
	}
	return strings.TrimSpace(overlay.EffectiveOverlay().Model)
}

// gitHooksActivationEnv is the git environment configuration that activates
// the codebox hooks for every git invocation in the guest. Environment config
// wins over a repo-local core.hooksPath (husky and similar), which a global
// git config would not; the wrappers then delegate to the repo's own hooks.
// GIT_CONFIG_COUNT requires git 2.31 or later, which every supported guest
// image provides.
func gitHooksActivationEnv() map[string]string {
	return map[string]string{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "core.hooksPath",
		"GIT_CONFIG_VALUE_0": guestGitHooksDir,
	}
}
