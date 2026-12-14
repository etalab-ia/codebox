package codebox

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// BrowserMCP is a version-pinned local MCP process installed in the selected
// guest. It is kept separate from remote endpoints because it has no URL or
// host-side health probe.
type BrowserMCP struct {
	ID          string
	Name        string
	Description string
	Package     string
	Version     string
	Command     string
	Args        []string
}

type MCPSelection struct {
	ID          string
	Description string
	Local       bool
}

// Context7 was withdrawn from the catalogue because the service is private
// and outside the State (#168). Playwright duplicated chrome-devtools (#175).
// The ids stay valid for manifests written before the withdrawal: start and
// doctor keep reading them, only new selections are refused.
const removedMCPExplanation = "n'est plus proposé par codebox"

// RemovedMCPIDs lists catalogue entries withdrawn from the offering, with the
// reason shown to the user when a previous selection still references them.
// data-gouv was withdrawn in #614.
var RemovedMCPIDs = map[string]string{
	"data-gouv": removedMCPExplanation + " ; la sélection existante est conservée mais inactive",
	"context7":  removedMCPExplanation + " (service privé hors de l'État) ; la sélection existante est conservée mais inactive",
	"playwright": removedMCPExplanation +
		" (doublon de chrome-devtools pour tester une application web) ; la sélection existante est conservée mais inactive",
}

// BrowserDownloadNote announces the guest browser cost while the chrome-devtools
// box is checked. Figures await Luis's final values; the disk figure is the P03
// measurement already cited by BrowserResourceGuidance and the memory figure is
// the default guest allocation.
const BrowserDownloadNote = "Le navigateur est téléchargé dans la sandbox au premier lancement (environ 2,6 Go). Prévoyez au moins 4 Go de mémoire."

var browserMPCCatalogue = map[string]BrowserMCP{
	"chrome-devtools": {
		ID: "chrome-devtools", Name: "chrome-devtools",
		Description: "navigateur dans la sandbox, pour tester une application web : console, réseau, performances",
		Package:     "chrome-devtools-mcp", Version: "1.10.1", Command: "chrome-devtools-mcp",
		// Both opt-outs are mandatory, not tuning (#370). Upstream enables
		// them by default: usage statistics go to Google's Clearcut endpoint,
		// and the performance tools send URLs taken from the recorded traces
		// to the CrUX API. Those URLs describe the project under test, so the
		// default contradicts the sealed-guest promise. They are passed as
		// flags rather than left to the guest environment so the composed
		// OpenCode config carries them and a test can assert them.
		Args: []string{
			"--browserUrl", "http://127.0.0.1:9222",
			"--no-usage-statistics",
			"--no-performance-crux",
		},
	},
}

// BrowserMCPs lists the individually selectable guest-local browser tools.
func BrowserMCPs() []BrowserMCP {
	return []BrowserMCP{browserMPCCatalogue["chrome-devtools"]}
}

func BrowserMCPByID(id string) (BrowserMCP, bool) {
	connector, ok := browserMPCCatalogue[id]
	return connector, ok
}

func browserMCPIDs(ids []string) []string {
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	var out []string
	for _, connector := range BrowserMCPs() {
		if selected[connector.ID] {
			out = append(out, connector.ID)
		}
	}
	return out
}

// nonBrowserMCPIDs returns the selection minus the browser connectors. Only
// the agent-vm path uses it: agent-vm has no browser image, so a Pi guest
// there must never be handed a chrome-devtools entry, even when the project
// manifest remembers a browser selection made on Microsandbox.
func nonBrowserMCPIDs(ids []string) []string {
	var out []string
	for _, id := range ids {
		if _, isBrowser := browserMPCCatalogue[id]; !isBrowser {
			out = append(out, id)
		}
	}
	return out
}

// HasBrowserMCPSelection reports whether a selection requires the browser guest profile.
func HasBrowserMCPSelection(ids []string) bool {
	return len(browserMCPIDs(ids)) > 0
}

func browserMCPInstallPackages(ids []string) []string {
	var packages []string
	for _, id := range browserMCPIDs(ids) {
		connector := browserMPCCatalogue[id]
		packages = append(packages, connector.Package+"@"+connector.Version)
	}
	return packages
}

func browserMCPBinaries(ids []string) []string {
	var binaries []string
	for _, id := range browserMCPIDs(ids) {
		binaries = append(binaries, browserMPCCatalogue[id].Command)
	}
	return binaries
}

// MCPSelections returns the full user-facing choice list in stable order.
func MCPSelections() []MCPSelection {
	choices := make([]MCPSelection, 0, len(browserMPCCatalogue))
	for _, connector := range BrowserMCPs() {
		choices = append(choices, MCPSelection{ID: connector.ID, Description: connector.Description, Local: true})
	}
	return choices
}

// ValidateMCPConnectorIDs validates and canonicalizes a user selection.
// Selections withdrawn from the catalogue stay readable so manifests written
// before the withdrawal keep starting; new user input goes through
// ValidateMCPNewSelection, which refuses them.
func ValidateMCPConnectorIDs(ids []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if _, local := browserMPCCatalogue[id]; !local {
			if _, removed := RemovedMCPIDs[id]; !removed {
				return nil, fmt.Errorf("MCP géré inconnu %q (catalogue géré : chrome-devtools)", id)
			}
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ValidateMCPNewSelection validates an interactive or flag selection: every id
// must be currently offered. Withdrawn ids are named with their reason instead
// of failing as unknown.
func ValidateMCPNewSelection(ids []string) ([]string, error) {
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if reason, removed := RemovedMCPIDs[id]; removed {
			return nil, fmt.Errorf("le MCP %q est refusé : %s", id, reason)
		}
	}
	return ValidateMCPConnectorIDs(ids)
}

func containsMCPConnector(ids []string, wanted string) bool {
	for _, id := range ids {
		if id == wanted {
			return true
		}
	}
	return false
}

func browserMCPOverlay(ids []string) (map[string]any, error) {
	valid, err := ValidateMCPConnectorIDs(ids)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]any)
	for _, id := range valid {
		connector, ok := browserMPCCatalogue[id]
		if !ok {
			continue
		}
		command := append([]string{connector.Command}, connector.Args...)
		entries[connector.Name] = map[string]any{
			"type":    "local",
			"command": command,
			"enabled": true,
		}
	}
	return entries, nil
}

func managedMCPOverlay(ids []string) (map[string]any, error) {
	return browserMCPOverlay(ids)
}

func canonicalMCPEntry(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}
