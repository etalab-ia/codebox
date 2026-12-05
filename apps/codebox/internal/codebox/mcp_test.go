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

func TestComposeConfigContentAddsOnlySelectedRemoteMCPs(t *testing.T) {
	content, err := ComposeConfigContent(ManagedOverlay{MCPConnectors: []string{"data-gouv", "context7"}})
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(content), &config); err != nil {
		t.Fatal(err)
	}
	servers := config["mcp"].(map[string]any)
	entry := servers["data-gouv"].(map[string]any)
	if entry["type"] != "remote" || entry["url"] != "https://mcp.data.gouv.fr/mcp" || entry["enabled"] != true {
		t.Errorf("unexpected data-gouv entry: %#v", entry)
	}
	if _, ok := servers["context7"]; ok {
		t.Fatal("withdrawn context7 must stay inactive: no managed entry")
	}
	if strings.Contains(content, "playwright") || strings.Contains(content, "chrome-devtools") {
		t.Fatal("P15 configuration included unrelated browser tooling")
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
	project := map[string]any{"mcp": map[string]any{"data-gouv": map[string]any{"type": "remote", "url": "https://other.example/mcp"}}}
	conflicts := DetectOverlayConflicts(project, ManagedOverlay{MCPConnectors: []string{"data-gouv"}})
	if len(conflicts) != 1 || conflicts[0].Field != "mcp.data-gouv" {
		t.Fatalf("conflicts = %#v", conflicts)
	}
}
