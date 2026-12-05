package codebox

import (
	"strings"
	"testing"
)

func TestComposePiMCPConfigRejectsUnknownServer(t *testing.T) {
	if _, err := ComposePiMCPConfig([]string{"unknown"}); err == nil {
		t.Fatal("an unknown MCP selection must fail rather than producing an incomplete guest config")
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
