package codebox

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateMCPConnectorIDs(t *testing.T) {
	got, err := ValidateMCPConnectorIDs([]string{" context7 ", "data-gouv", "context7"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "context7,data-gouv" {
		t.Fatalf("connector IDs = %v", got)
	}
	if _, err := ValidateMCPConnectorIDs([]string{"uncurated-tool"}); err == nil {
		t.Fatal("uncurated connector was accepted")
	}
}

func TestWithdrawnMCPSelectionStaysInactiveInOverlay(t *testing.T) {
	content, err := ComposeConfigContent(ManagedOverlay{MCPConnectors: []string{"context7"}})
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(content), &config); err != nil {
		t.Fatal(err)
	}
	if servers, ok := config["mcp"].(map[string]any); ok {
		if _, active := servers["context7"]; active {
			t.Fatal("withdrawn context7 became an active managed entry")
		}
	}
}

func TestDetectOverlayConflictsForManagedMCPName(t *testing.T) {
	project := map[string]any{"mcp": map[string]any{"chrome-devtools": map[string]any{"type": "local", "command": []any{"other-mcp"}}}}
	conflicts := DetectOverlayConflicts(project, ManagedOverlay{MCPConnectors: []string{"chrome-devtools"}})
	if len(conflicts) != 1 || conflicts[0].Field != "mcp.chrome-devtools" {
		t.Fatalf("conflicts = %#v", conflicts)
	}
}

// TestDataGouvRemovedLegacyManifestsLoad pins the #614 withdrawal: a manifest
// written before it keeps loading, but data-gouv is refused as a new
// selection and reaches neither the OpenCode overlay nor Pi's mcp.json.
func TestDataGouvRemovedLegacyManifestsLoad(t *testing.T) {
	ids, err := ValidateMCPConnectorIDs([]string{"data-gouv", "chrome-devtools"})
	if err != nil || strings.Join(ids, ",") != "chrome-devtools,data-gouv" {
		t.Fatalf("legacy selection = %v, %v; want it to keep loading", ids, err)
	}
	reason := RemovedMCPIDs["data-gouv"]
	if reason == "" {
		t.Fatal("data-gouv has no removal reason")
	}
	if _, err := ValidateMCPNewSelection([]string{"data-gouv"}); err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("new data-gouv selection error = %v, want the removal reason %q", err, reason)
	}
	overlay, err := managedMCPOverlay([]string{"data-gouv"})
	if err != nil {
		t.Fatal(err)
	}
	for name, entry := range overlay {
		if e, ok := entry.(map[string]any); ok && e["type"] == "remote" {
			t.Fatalf("managed overlay still carries the remote entry %q: %#v", name, entry)
		}
	}
	raw, err := ComposePiMCPConfig([]string{"data-gouv"})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("mcp.json is invalid: %v\n%s", err, raw)
	}
	if doc.MCPServers == nil || len(doc.MCPServers) != 0 {
		t.Fatalf("Pi mcpServers = %v, want an empty object", doc.MCPServers)
	}
}
