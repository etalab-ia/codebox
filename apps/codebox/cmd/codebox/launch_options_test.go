package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// TestRememberHarnessPiThenPlainLaunch pins the core of #737: a launch with
// --harness pi stores pi in the manifest, a plain launch then resolves pi
// without any flag, and a plain launch never rewrites the file. Because the
// desired harness equals the one the sandbox was created with, creationFixedReasons
// has no "l'agent a changé" cause, so no recreate prompt appears.
func TestRememberHarnessPiThenPlainLaunch(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "")
	t.Setenv("RUNTIME", "")
	root := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{}); err != nil {
		t.Fatal(err)
	}
	written, err := rememberLaunchOptions(root, parsedArgs{action: "attach", harness: "pi"}, codebox.RuntimeMicrosandbox)
	if err != nil || !written {
		t.Fatalf("rememberLaunchOptions(harness pi) = %v, %v; want true, nil", written, err)
	}
	got, err := resolveHarnessSelection("", root)
	if err != nil || got != codebox.HarnessPi {
		t.Fatalf("resolveHarnessSelection after storing pi = %q, %v; want pi", got, err)
	}
	path := codebox.ProjectManifestPath(root)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	written, err = rememberLaunchOptions(root, parsedArgs{action: "attach"}, codebox.RuntimeMicrosandbox)
	if err != nil || written {
		t.Fatalf("plain rememberLaunchOptions = %v, %v; want false, nil", written, err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("a plain rememberLaunchOptions rewrote the manifest bytes")
	}
}

// TestRememberBrowserThenPlainLaunch pins that --browser stores the
// chrome-devtools connector, which a plain launch then resolves without a flag.
func TestRememberBrowserThenPlainLaunch(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "")
	t.Setenv("RUNTIME", "")
	root := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{}); err != nil {
		t.Fatal(err)
	}
	written, err := rememberLaunchOptions(root, parsedArgs{action: "attach", browser: true}, codebox.RuntimeMicrosandbox)
	if err != nil || !written {
		t.Fatalf("rememberLaunchOptions(browser) = %v, %v; want true, nil", written, err)
	}
	selection, err := resolveMCPSelection(root)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, id := range selection {
		if id == "chrome-devtools" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("resolveMCPSelection after storing browser = %v; want chrome-devtools exactly once", selection)
	}
}

// TestNoBrowserClearsStoredBrowser pins the opt-out: --no-browser removes the
// stored connector, so a plain launch runs without the browser again.
func TestNoBrowserClearsStoredBrowser(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "")
	t.Setenv("RUNTIME", "")
	root := t.TempDir()
	pm := codebox.ProjectManifest{MCPConnectors: []string{"chrome-devtools"}}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
		t.Fatal(err)
	}
	written, err := rememberLaunchOptions(root, parsedArgs{action: "attach", noBrowser: true}, codebox.RuntimeMicrosandbox)
	if err != nil || !written {
		t.Fatalf("rememberLaunchOptions(noBrowser) = %v, %v; want true, nil", written, err)
	}
	selection, err := resolveMCPSelection(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range selection {
		if id == "chrome-devtools" {
			t.Fatalf("resolveMCPSelection after noBrowser = %v; still contains chrome-devtools", selection)
		}
	}
}

// TestBrowserAcceptedWithStoredPi pins the #743 scope: with pi stored in the
// manifest, --browser adds chrome-devtools instead of erroring, because the
// browser profile now exists for Pi on Microsandbox.
func TestBrowserAcceptedWithStoredPi(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "")
	root := t.TempDir()
	pm := codebox.ProjectManifest{Harness: "pi"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
		t.Fatal(err)
	}
	harness, err := resolveHarnessSelection("", root)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := applyBrowserFlag(nil, true, harness, true)
	if err != nil || !slices.Contains(selection, "chrome-devtools") {
		t.Fatalf("applyBrowserFlag with stored pi = %v, %v; want chrome-devtools accepted on Microsandbox", selection, err)
	}
}

// TestHarnessOpencodeResetsDefault pins the way back to the default
// harness: --harness opencode clears the stored value instead of writing
// the literal default.
func TestHarnessOpencodeResetsDefault(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "")
	t.Setenv("RUNTIME", "")
	root := t.TempDir()
	pm := codebox.ProjectManifest{Harness: "pi"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
		t.Fatal(err)
	}
	written, err := rememberLaunchOptions(root, parsedArgs{action: "attach", harness: "opencode"}, codebox.RuntimeMicrosandbox)
	if err != nil || !written {
		t.Fatalf("rememberLaunchOptions(harness opencode) = %v, %v; want true, nil", written, err)
	}
	got, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if got.Harness != "" {
		t.Fatalf("Harness after --harness opencode = %q; want empty (default)", got.Harness)
	}
}

// TestRememberSkipsMissingOrBrokenManifest pins that rememberLaunchOptions
// never creates or rewrites a manifest it cannot read: a missing file and an
// invalid JSON both leave the disk untouched and report "nothing written".
func TestRememberSkipsMissingOrBrokenManifest(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "")
	t.Setenv("RUNTIME", "")
	root := t.TempDir()
	path := codebox.ProjectManifestPath(root)
	written, err := rememberLaunchOptions(root, parsedArgs{action: "attach", harness: "pi"}, codebox.RuntimeMicrosandbox)
	if err != nil || written {
		t.Fatalf("missing manifest: rememberLaunchOptions = %v, %v; want false, nil", written, err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("missing manifest: project.json was created (stat error: %v)", statErr)
	}

	broken := t.TempDir()
	brokenPath := codebox.ProjectManifestPath(broken)
	if err := os.MkdirAll(filepath.Dir(brokenPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brokenPath, []byte("{pas du json"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(brokenPath)
	if err != nil {
		t.Fatal(err)
	}
	written, err = rememberLaunchOptions(broken, parsedArgs{action: "attach", browser: true}, codebox.RuntimeMicrosandbox)
	if err != nil || written {
		t.Fatalf("broken manifest: rememberLaunchOptions = %v, %v; want false, nil", written, err)
	}
	after, err := os.ReadFile(brokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("a broken manifest was rewritten")
	}
}

// TestParseArgsNoBrowser pins the --no-browser flag: it parses alone, and the
// pair --browser --no-browser is refused in both orders.
func TestParseArgsNoBrowser(t *testing.T) {
	p, err := parseArgs([]string{"--no-browser"})
	if err != nil || !p.noBrowser {
		t.Fatalf("parseArgs(--no-browser) = %+v, %v; want noBrowser set", p, err)
	}
	if p, _ := parseArgs([]string{"--browser"}); p.noBrowser {
		t.Fatal("noBrowser set without --no-browser")
	}
	if p, _ := parseArgs(nil); p.noBrowser {
		t.Fatal("noBrowser set with no flags")
	}
	for _, args := range [][]string{{"--browser", "--no-browser"}, {"--no-browser", "--browser"}} {
		if _, err := parseArgs(args); err == nil || !strings.Contains(err.Error(), "Sélectionnez --browser ou --no-browser") {
			t.Fatalf("parseArgs(%v) = %v; want the pair refusal", args, err)
		}
	}
}
