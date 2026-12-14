package codebox

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestComposePiMCPConfigRejectsUnknownServer(t *testing.T) {
	if _, err := ComposePiMCPConfig([]string{"unknown"}); err == nil {
		t.Fatal("an unknown MCP selection must fail rather than producing an incomplete guest config")
	}
}

// Pi 1.6.0 launches a stdio server from its command and args; the entry must
// carry the same pinned command and opt-out flags as the OpenCode overlay, and
// be exposed directly to the model (Pi's default "codemode" exposure hides a
// server's tools from the agent).
func TestComposePiMCPConfigRendersTheBrowserServer(t *testing.T) {
	raw, err := ComposePiMCPConfig([]string{"chrome-devtools"})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Command  string   `json:"command"`
			Args     []string `json:"args"`
			Exposure string   `json:"exposure"`
			Enabled  bool     `json:"enabled"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("mcp.json is invalid: %v\n%s", err, raw)
	}
	entry, ok := doc.MCPServers["chrome-devtools"]
	if !ok {
		t.Fatalf("mcpServers = %#v, want a chrome-devtools entry", doc.MCPServers)
	}
	if entry.Command != "chrome-devtools-mcp" || !entry.Enabled || entry.Exposure != "direct" {
		t.Fatalf("chrome-devtools entry = %+v", entry)
	}
	if !slices.Contains(entry.Args, "--browserUrl") || !slices.Contains(entry.Args, "--no-usage-statistics") || !slices.Contains(entry.Args, "--no-performance-crux") {
		t.Fatalf("chrome-devtools args = %v, want the browser URL and both upstream opt-outs", entry.Args)
	}
}

func TestComposePiMCPConfigWithNoSelectionIsStillAnEmptyObject(t *testing.T) {
	raw, err := ComposePiMCPConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("mcp.json is invalid: %v\n%s", err, raw)
	}
	if doc.MCPServers == nil {
		t.Fatalf("mcpServers is null, want an empty object:\n%s", raw)
	}
	if len(doc.MCPServers) != 0 {
		t.Fatalf("mcpServers = %#v, want an empty object", doc.MCPServers)
	}
}

func TestPiManagedConfigRejectsUnknownMCP(t *testing.T) {
	m := newTestMicrosandbox(t, &fakeMSBClient{})
	m.cfg.Harness = HarnessPi
	m.OpenCodeOverlay = albertOverlay()
	m.OpenCodeOverlay.MCPConnectors = []string{"unknown"}
	if err := m.piManagedConfigError(); err == nil || !strings.Contains(err.Error(), "MCP") {
		t.Fatalf("Pi managed config error = %v, want the MCP selection failure", err)
	}
}

func TestPiPrepScriptChangeRequiresGuestMigration(t *testing.T) {
	m := newTestMicrosandbox(t, &fakeMSBClient{})
	m.cfg.Harness = HarnessPi
	m.OpenCodeOverlay = albertOverlay()
	m.OpenCodeOverlay.MCPConnectors = []string{"data-gouv"}
	desired := m.desiredState(true, nil, nil)
	if desired.GuestProfile == "" {
		t.Fatal("Pi desired state does not identify its persisted prep script")
	}
	applied := desired.toState()
	if creationFixedChanged(&applied, desired) {
		t.Fatal("a newly prepared Pi guest must not immediately recreate")
	}
	// States written before native MCP support carry no Pi prep profile. The
	// old script publishes the fingerprint verbatim without writing mcp.json.
	applied.GuestProfile = ""
	if !creationFixedChanged(&applied, desired) {
		t.Fatal("an old Pi prep script must require explicit recreation to apply mcp.json")
	}
}

func TestPiPrepWritesMCPBeforeReadinessMarker(t *testing.T) {
	marker := strings.Index(piGuestPrepScript, `printf '%s\n' "$CODEBOX_PI_CONFIG_FINGERPRINT"`)
	for _, path := range []string{"models.json", "settings.json", "mcp.json"} {
		at := strings.Index(piGuestPrepScript, `> "$HOME/.pi/agent/`+path+`"`)
		if at < 0 || marker < 0 || at > marker {
			t.Fatalf("Pi prep must write %s before pi-config-ready:\n%s", path, piGuestPrepScript)
		}
	}
}
