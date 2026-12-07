package main

import (
	"fmt"
	"slices"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// chromeDevTools is the managed MCP connector identifier of the test browser.
// --browser stores it in the project manifest, --no-browser removes it.
const chromeDevTools = "chrome-devtools"

// rememberLaunchOptions writes the explicit launch flags into the project
// manifest (.codebox/project.json), so a plain `codebox` reuses them and the
// sandbox is not recreated (losing the agent sessions) on the next launch
// (#737). Only explicit command-line flags are stored: CODEBOX_HARNESS,
// RUNTIME and --acknowledge-guest-credentials are never written, keeping the
// credential guarantee unchanged.
//
// A missing or unreadable manifest returns false, nil and is never
// overwritten: launch readers tolerate a broken manifest (offerProjectInit
// already warns about it), so storing must not turn a salvageable file into a
// rewritten one. Each value is applied only when its flag was given, and the
// manifest is written only when a field actually changed, so a plain launch
// never rewrites the file.
//
// The returned bool reports whether the manifest was written; the caller
// decides how to surface a write error (a write failure never blocks the
// launch).
func rememberLaunchOptions(projectRoot string, parsed parsedArgs, rt codebox.Runtime) (bool, error) {
	path := codebox.ProjectManifestPath(projectRoot)
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, path)
	if err != nil {
		return false, nil
	}
	changed := false
	// opencode is the default, so an explicit return to it clears the field
	// instead of writing the literal default; the manifest stays minimal.
	if parsed.harness != "" {
		value := parsed.harness
		if codebox.Harness(parsed.harness) == codebox.HarnessOpenCode {
			value = ""
		}
		if pm.Harness != value {
			pm.Harness = value
			changed = true
		}
	}
	if parsed.runtime != "" {
		if pm.Runtime != string(rt) {
			pm.Runtime = string(rt)
			changed = true
		}
	}
	if parsed.browser {
		if !slices.Contains(pm.MCPConnectors, chromeDevTools) {
			pm.MCPConnectors = append(pm.MCPConnectors, chromeDevTools)
			changed = true
		}
	}
	if parsed.noBrowser {
		if slices.Contains(pm.MCPConnectors, chromeDevTools) {
			pm.MCPConnectors = slices.DeleteFunc(pm.MCPConnectors, func(id string) bool {
				return id == chromeDevTools
			})
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, path, pm); err != nil {
		return false, fmt.Errorf("écriture de %s : %w", path, err)
	}
	return true, nil
}
