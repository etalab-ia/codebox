package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

func TestParseArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		action  string
		runtime string
		version bool
	}{
		{"bare attaches", nil, "attach", "", false},
		{"leading runtime flag attaches", []string{"--microsandbox"}, "attach", "--microsandbox", false},
		{"agent-vm leading runtime flag", []string{"--agent-vm"}, "attach", "--agent-vm", false},
		{"runtime flag then command", []string{"--microsandbox", "start"}, "start", "--microsandbox", false},
		{"agent-vm command then runtime flag", []string{"start", "--agent-vm"}, "start", "--agent-vm", false},
		{"command then runtime flag", []string{"start", "--microsandbox"}, "start", "--microsandbox", false},
		{"explicit start", []string{"start", "--microsandbox"}, "start", "--microsandbox", false},
		{"stop", []string{"stop"}, "stop", "", false},
		{"check", []string{"check"}, "check", "", false},
		{"logs", []string{"logs", "--agent-vm"}, "logs", "--agent-vm", false},
		{"help", []string{"help"}, "help", "", false},
		{"help flag", []string{"--help"}, "help", "", false},
		{"version subcommand", []string{"version"}, "version", "", false},
		{"version long flag", []string{"--version"}, "attach", "", true},
		{"version short flag", []string{"-V"}, "attach", "", true},
		{"version lowercase alias", []string{"-v"}, "attach", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseArgs(c.args)
			if err != nil {
				t.Fatalf("parseArgs(%v): %v", c.args, err)
			}
			if got.action != c.action {
				t.Errorf("action = %q, want %q", got.action, c.action)
			}
			if got.runtime != c.runtime {
				t.Errorf("runtime = %q, want %q", got.runtime, c.runtime)
			}
			if got.version != c.version {
				t.Errorf("version = %v, want %v", got.version, c.version)
			}
		})
	}
}

func TestParseArgsLogsFollow(t *testing.T) {
	for _, args := range [][]string{{"logs", "--follow", "--microsandbox"}, {"--follow", "logs"}} {
		parsed, err := parseArgs(args)
		if err != nil {
			t.Errorf("parseArgs(%v): %v", args, err)
		} else if parsed.action != "logs" || !parsed.follow {
			t.Errorf("parseArgs(%v) = %+v, want logs with follow", args, parsed)
		}
	}
	parsed, err := parseArgs([]string{"logs"})
	if err != nil || parsed.follow {
		t.Fatalf("logs must terminate by default: %+v, %v", parsed, err)
	}
	if _, err := parseArgs([]string{"logs", "--follow", "--follow"}); err == nil {
		t.Fatal("duplicate --follow must be rejected")
	}
	if _, err := parseArgs([]string{"start", "--follow"}); err == nil {
		t.Fatal("--follow must be rejected outside logs")
	}
}

func TestParseArgsNetworkFlag(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"start", "--network", "strict"}, "strict"},
		{[]string{"--network=registries", "start"}, "registries"},
		{[]string{"acp", "--network", "open"}, "open"},
	} {
		parsed, err := parseArgs(tc.args)
		if err != nil {
			t.Fatalf("parseArgs(%v): %v", tc.args, err)
		}
		if parsed.networkMode != tc.want {
			t.Fatalf("parseArgs(%v).networkMode = %q, want %q", tc.args, parsed.networkMode, tc.want)
		}
	}
	for _, bad := range [][]string{
		{"start", "--network"},
		{"start", "--network="},
		{"start", "--network", "strict", "--network", "open"},
	} {
		if _, err := parseArgs(bad); err == nil {
			t.Fatalf("parseArgs(%v) should fail", bad)
		}
	}
}

func TestResolveEnabledAlbertModelsKeepsActiveModelAvailable(t *testing.T) {
	setupTestEnv(t)
	path, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	choices := codebox.CuratedAlbertModels()
	if err := codebox.WriteUserSettings(codebox.DefaultFS, path, codebox.UserSettings{
		SchemaVersion: 1,
		DefaultModel:  choices[1].Ref(),
		Models:        []string{choices[1].ID},
	}); err != nil {
		t.Fatal(err)
	}
	got := resolveEnabledAlbertModels(choices[0].Ref())
	var ids []string
	for _, model := range got {
		ids = append(ids, model.ID)
	}
	if len(ids) != 2 || ids[0] != choices[1].OpenCodeID || ids[1] != choices[0].OpenCodeID {
		t.Fatalf("configured model keys = %v; selected and active default models must both be available", ids)
	}
}

func TestResolveEnabledAlbertModelsDefaultsToAllCuratedModels(t *testing.T) {
	setupTestEnv(t)
	root := t.TempDir()
	got := resolveEnabledAlbertModelsForProject(root, "albert/deepseek-v4-flash")
	choices := codebox.CuratedAlbertModels()
	if len(got) != len(choices) {
		t.Fatalf("default Albert models count = %d (%+v), want all %d curated models", len(got), got, len(choices))
	}
	for i, choice := range choices {
		if got[i].ID != choice.OpenCodeID || got[i].ModelID != choice.ID {
			t.Fatalf("default model[%d] = %+v, want %s (%s)", i, got[i], choice.OpenCodeID, choice.ID)
		}
	}
}

func TestResolveEnabledAlbertModelsPrefersProjectManifest(t *testing.T) {
	setupTestEnv(t)
	path, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	choices := codebox.CuratedAlbertModels()
	if err := codebox.WriteUserSettings(codebox.DefaultFS, path, codebox.UserSettings{
		SchemaVersion: 2,
		Models:        []string{choices[0].ID},
	}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         choices[2].Ref(),
		Models:        []string{choices[2].ID, choices[3].ID},
	}); err != nil {
		t.Fatal(err)
	}
	got := resolveEnabledAlbertModelsForProject(root, choices[2].Ref())
	if len(got) != 2 || got[0].ID != choices[2].OpenCodeID || got[1].ID != choices[3].OpenCodeID {
		t.Fatalf("project manifest models = %+v, want [%s %s]", got, choices[2].OpenCodeID, choices[3].OpenCodeID)
	}
}

func TestResolveProjectWideModelsDoesNotFallBackToUnselectedProvider(t *testing.T) {
	setupTestEnv(t)
	path, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	choices := codebox.CuratedAlbertModels()
	if err := codebox.WriteUserSettings(codebox.DefaultFS, path, codebox.UserSettings{
		SchemaVersion: 2,
		Models:        []string{choices[0].ID, "mistral/mistral-large-latest"},
	}); err != nil {
		t.Fatal(err)
	}
	providers, err := codebox.ResolveProviders([]codebox.ProviderSettings{
		{Kind: codebox.ProviderAlbert},
		{Kind: codebox.ProviderMistral},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Case 1: project selects only Mistral models -> Albert must not fall back to user/curated models.
	mistralOnlyRoot := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(mistralOnlyRoot), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         "mistral/mistral-large-latest",
		Models:        []string{"mistral/mistral-large-latest"},
	}); err != nil {
		t.Fatal(err)
	}
	if albertGot := resolveEnabledAlbertModelsForProject(mistralOnlyRoot, "mistral/mistral-large-latest"); len(albertGot) != 0 {
		t.Fatalf("unchecked Albert models reappeared: %+v", albertGot)
	}
	// Case 2: project selects only Albert models -> Mistral must not fall back to user settings.
	albertOnlyRoot := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(albertOnlyRoot), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         choices[2].Ref(),
		Models:        []string{choices[2].ID},
	}); err != nil {
		t.Fatal(err)
	}
	if overlays := resolveProviderOverlaysForProject(albertOnlyRoot, providers, choices[2].Ref()); len(overlays) != 0 {
		t.Fatalf("unchecked Mistral models reappeared: %+v", overlays)
	}
}

func TestResolveEnabledAlbertModelsMapsLegacyFullID(t *testing.T) {
	setupTestEnv(t)
	path, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	deepseek := codebox.CuratedAlbertModels()[1]
	if err := codebox.WriteUserSettings(codebox.DefaultFS, path, codebox.UserSettings{
		SchemaVersion: 1,
		DefaultModel:  "albert/" + deepseek.ID,
		Models:        []string{deepseek.ID},
	}); err != nil {
		t.Fatal(err)
	}
	got := resolveEnabledAlbertModels("albert/" + deepseek.ID)
	if len(got) != 1 || got[0].ID != deepseek.OpenCodeID || got[0].Output != 65536 || got[0].ModelID != deepseek.ID {
		t.Fatalf("legacy DeepSeek model config = %+v", got)
	}
}

func TestResolveModelSelectionCanonicalizesLegacyAlbertReference(t *testing.T) {
	choice := codebox.CuratedAlbertModels()[1]
	t.Setenv("CODEBOX_MODEL", "albert/"+choice.ID)
	if got := resolveModelSelection(t.TempDir()); got != choice.Ref() {
		t.Fatalf("legacy model reference = %q, want canonical %q", got, choice.Ref())
	}
}

func TestLocalProviderOverlayFeedsBothOpenCodeAndPi(t *testing.T) {
	setupTestEnv(t)
	root := t.TempDir()
	localPS := codebox.ProviderSettings{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         "local/qwen2.5:3b",
		Models:        []string{"local/qwen2.5:3b", "local/llama3.2:3b"},
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, localPS},
	}); err != nil {
		t.Fatal(err)
	}
	providers, err := codebox.ResolveProviders([]codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, localPS})
	if err != nil {
		t.Fatal(err)
	}
	overlays := resolveProviderOverlaysForProject(root, providers, resolveModelSelection(root))
	if len(overlays) != 1 || overlays[0].Kind != string(codebox.ProviderLocal) || len(overlays[0].Models) != 2 {
		t.Fatalf("local provider overlays = %+v", overlays)
	}
	managed := codebox.ManagedOverlay{
		Model:         resolveModelSelection(root),
		AlbertEnabled: true,
		Models:        resolveEnabledAlbertModelsForProject(root, resolveModelSelection(root)),
		Providers:     overlays,
	}
	ocContent, err := codebox.ComposeConfigContent(managed)
	if err != nil {
		t.Fatalf("ComposeConfigContent: %v", err)
	}
	var oc map[string]any
	if err := json.Unmarshal([]byte(ocContent), &oc); err != nil {
		t.Fatal(err)
	}
	if oc["model"] != "local/qwen2.5:3b" {
		t.Fatalf("OpenCode model = %v", oc["model"])
	}
	if _, hasSmall := oc["small_model"]; hasSmall {
		t.Fatalf("small_model must not be emitted: %v", oc["small_model"])
	}
	piContent, err := codebox.ComposePiModelsConfig(managed)
	if err != nil {
		t.Fatalf("ComposePiModelsConfig: %v", err)
	}
	if !strings.Contains(piContent, `"local"`) || !strings.Contains(piContent, `"qwen2.5:3b"`) || !strings.Contains(piContent, `"llama3.2:3b"`) {
		t.Fatalf("Pi models.json missing local provider/models:\n%s", piContent)
	}
}

func TestResolveProviderOverlaysProbesLocalServerWhenNoModelsConfigured(t *testing.T) {
	t.Run("probes when no explicit model selection exists", func(t *testing.T) {
		setupTestEnv(t)
		root := t.TempDir()
		if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
			SchemaVersion: 8,
			Model:         "albert/deepseek-v4-flash",
			Providers: []codebox.ProviderSettings{
				{Kind: codebox.ProviderAlbert},
				{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"},
			},
		}); err != nil {
			t.Fatal(err)
		}
		origProbe := probeLocalModelServerFn
		t.Cleanup(func() { probeLocalModelServerFn = origProbe })
		probeLocalModelServerFn = func(context.Context, string) ([]string, error) {
			return []string{"qwen2.5:3b"}, nil
		}
		providers, err := codebox.ResolveProviders([]codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		overlays := resolveProviderOverlaysForProject(root, providers, "albert/deepseek-v4-flash")
		if len(overlays) != 1 || overlays[0].Kind != string(codebox.ProviderLocal) || len(overlays[0].Models) != 1 || overlays[0].Models[0].ID != "qwen2.5:3b" {
			t.Fatalf("expected probed Ollama model in overlays, got %+v", overlays)
		}
		piContent, err := codebox.ComposePiModelsConfig(codebox.ManagedOverlay{
			Model:         "albert/deepseek-v4-flash",
			AlbertEnabled: true,
			Providers:     overlays,
		})
		if err != nil {
			t.Fatalf("ComposePiModelsConfig: %v", err)
		}
		if !strings.Contains(piContent, `"local"`) || !strings.Contains(piContent, `"qwen2.5:3b"`) {
			t.Fatalf("Pi models.json missing probed Ollama model:\n%s", piContent)
		}
	})

	t.Run("honors explicit remote-only model selection without probing local server", func(t *testing.T) {
		setupTestEnv(t)
		root := t.TempDir()
		if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
			SchemaVersion: 8,
			Model:         "albert/deepseek-v4-flash",
			Models:        []string{"albert/deepseek-v4-flash"},
			Providers: []codebox.ProviderSettings{
				{Kind: codebox.ProviderAlbert},
				{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"},
			},
		}); err != nil {
			t.Fatal(err)
		}
		origProbe := probeLocalModelServerFn
		t.Cleanup(func() { probeLocalModelServerFn = origProbe })
		probeLocalModelServerFn = func(context.Context, string) ([]string, error) {
			t.Fatal("must not probe local server when an explicit model selection excluded local models")
			return []string{"qwen2.5:3b"}, nil
		}
		providers, err := codebox.ResolveProviders([]codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		overlays := resolveProviderOverlaysForProject(root, providers, "albert/deepseek-v4-flash")
		if len(overlays) != 0 {
			t.Fatalf("expected local models to stay excluded when explicit selection omitted them, got %+v", overlays)
		}
	})
}

func TestResolveMCPSelection(t *testing.T) {
	root := t.TempDir()
	if ids, err := resolveMCPSelection(root); err != nil || len(ids) != 0 {
		t.Fatalf("missing manifest selection = %v, %v", ids, err)
	}
	path := codebox.ProjectManifestPath(root)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, path, codebox.ProjectManifest{MCPConnectors: []string{"context7", "data-gouv"}}); err != nil {
		t.Fatal(err)
	}
	if ids, err := resolveMCPSelection(root); err != nil || strings.Join(ids, ",") != "context7,data-gouv" {
		t.Fatalf("valid manifest selection = %v, %v", ids, err)
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, path, codebox.ProjectManifest{MCPConnectors: []string{"browser"}}); err != nil {
		t.Fatal(err)
	}
	if ids, err := resolveMCPSelection(root); err == nil || len(ids) != 0 || !strings.Contains(err.Error(), "MCP géré inconnu") {
		t.Fatalf("invalid manifest selection = %v, %v; want a hard validation error", ids, err)
	}
}

func TestOpenCodeAttachArgsResumesLastSession(t *testing.T) {
	resumeArgs, warn := codebox.OpenCodeResumeArgs(true, nil, "--continue continue the last session", nil)
	if warn {
		t.Fatal("supported CLI with a prior session must not warn")
	}
	got := strings.Join(openCodeAttachArgs("http://127.0.0.1:4096", resumeArgs), " ")
	want := "--server http://127.0.0.1:4096 --continue"
	if got != want {
		t.Fatalf("OpenCode attach args = %q, want %q", got, want)
	}
}

func TestOpenCodeAttachArgsFallsBackWhenContinueIsUnsupported(t *testing.T) {
	resumeArgs, warn := codebox.OpenCodeResumeArgs(true, nil, "Options: --session session id", nil)
	if !warn {
		t.Fatal("unsupported CLI with a prior session must warn")
	}
	got := strings.Join(openCodeAttachArgs("http://127.0.0.1:4096", resumeArgs), " ")
	want := "--server http://127.0.0.1:4096"
	if got != want {
		t.Fatalf("OpenCode attach args = %q, want the compatible fresh-session command %q", got, want)
	}
}

func TestOpenCodeAttachArgsStartsNewWithoutPriorSession(t *testing.T) {
	resumeArgs, warn := codebox.OpenCodeResumeArgs(false, nil, "--continue", nil)
	if warn || len(resumeArgs) != 0 {
		t.Fatalf("first launch resume decision = (%v, %t), want no flag and no warning", resumeArgs, warn)
	}
	got := strings.Join(openCodeAttachArgs("http://127.0.0.1:4096", resumeArgs), " ")
	want := "--server http://127.0.0.1:4096"
	if got != want {
		t.Fatalf("OpenCode attach args = %q, want %q", got, want)
	}
}

// TestParseArgsRejectsCode covers the deliberate break with the old CLI: the
// `code` command is gone and the error explains the replacement.
func TestParseArgsRejectsCode(t *testing.T) {
	_, err := parseArgs([]string{"code"})
	if err == nil {
		t.Fatal("expected an error for the removed `code` command")
	}
	if !strings.Contains(err.Error(), "'code' a été supprimée") {
		t.Fatalf("error = %q, want the migration message", err)
	}
	if !strings.Contains(err.Error(), "Microsandbox/full par défaut") {
		t.Fatalf("error = %q, want the default guest TUI behavior", err)
	}
}

func TestParseArgsRejectsUnknown(t *testing.T) {
	for _, args := range [][]string{{"foo"}, {"--podman"}, {"start", "stop"}, {"--docker", "--agent-vm"}} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v): expected an error", args)
		}
	}
}

// TestParseArgsRejectsDocker covers the removal of the Docker runtime: --docker
// is no longer a known flag and must be reported as such.
func TestParseArgsRejectsDocker(t *testing.T) {
	_, err := parseArgs([]string{"--docker"})
	if err == nil || !strings.Contains(err.Error(), "Argument inconnu : --docker") {
		t.Fatalf("error = %v, want an unknown-argument error for --docker", err)
	}
}

// TestParseArgsRejectsTart covers the removal of the Tart runtime: --tart and
// the removed Tart guest subcommands must be rejected as unknown arguments.
func TestParseArgsRejectsTart(t *testing.T) {
	for _, arg := range []string{"--tart", "__guest-bootstrap", "__guest-prepare", "__guest-secrets"} {
		_, err := parseArgs([]string{arg})
		if err == nil || !strings.Contains(err.Error(), "Argument inconnu : "+arg) {
			t.Fatalf("parseArgs([%q]) = %v, want an unknown-argument error", arg, err)
		}
	}
}

func TestParseArgsConflictingRuntimes(t *testing.T) {
	for _, args := range [][]string{{"--microsandbox", "--agent-vm"}, {"--agent-vm", "--microsandbox"}} {
		_, err := parseArgs(args)
		if err == nil || !strings.Contains(err.Error(), "Sélectionnez exactement un runtime") {
			t.Fatalf("parseArgs(%v) = %v, want the runtime conflict message", args, err)
		}
	}
}

// TestRunNeedsNoRuntimeForLocalActions guards a regression where the dispatch
// resolved a runtime before handling actions that do not need one: `codebox
// version` used to fail with "select --microsandbox or --agent-vm, ...".
func TestRunNeedsNoRuntimeForLocalActions(t *testing.T) {
	t.Setenv("RUNTIME", "")
	home := t.TempDir()
	// LoadConfigEnvQuiet generates and stores the per-host backend password,
	// so run must point the home at a disposable dir.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, args := range [][]string{{"version"}, {"help"}, {"-V"}} {
		if _, err := run(args); err != nil {
			t.Errorf("run(%v) = %v, want no error", args, err)
		}
	}
}

// TestApplyIsolationPrecedence pins the flag-over-environment contract at the
// entry point: an explicit --isolation value wins even when ISOLATION in .env
// is invalid, so a typo is always recoverable from the command line. The
// resolved value is applied to the returned config, which is what the backends
// are constructed from.
func TestApplyIsolationPrecedence(t *testing.T) {
	brokenEnv := codebox.Config{
		Isolation:    codebox.IsolationBackend,
		IsolationErr: fmt.Errorf("ISOLATION must be backend or full, got %q", "sometimes"),
	}

	// No flag, broken env: the error surfaces and the config is untouched.
	got, err := applyIsolation(brokenEnv, "", "")
	if err == nil {
		t.Fatal("an invalid ISOLATION must be surfaced when no flag is given")
	}
	if got.Isolation != codebox.IsolationBackend {
		t.Errorf("failed resolution must not change the level, got %q", got.Isolation)
	}

	// Explicit flag, broken env: the flag wins and the level is applied.
	got, err = applyIsolation(brokenEnv, "full", "")
	if err != nil {
		t.Fatalf("an explicit flag must override an invalid ISOLATION: %v", err)
	}
	if got.Isolation != codebox.IsolationFull {
		t.Errorf("Isolation = %q, want full (the resolved flag value)", got.Isolation)
	}
	if got.IsolationErr != nil {
		t.Errorf("IsolationErr must be cleared once the flag resolves the level: %v", got.IsolationErr)
	}

	// Explicit flag, valid env: the flag still wins.
	got, err = applyIsolation(codebox.Config{Isolation: codebox.IsolationBackend}, "full", "")
	if err != nil || got.Isolation != codebox.IsolationFull {
		t.Errorf("applyIsolation(valid env, full) = (%q, %v)", got.Isolation, err)
	}
}

// TestParseArgsStopAll pins the --all flag: it parses on the stop command and
// is rejected as a duplicate.
func TestParseArgsStopAll(t *testing.T) {
	p, err := parseArgs([]string{"stop", "--all"})
	if err != nil {
		t.Fatalf("parseArgs(stop --all): %v", err)
	}
	if p.action != "stop" || !p.stopAll {
		t.Fatalf("parseArgs(stop --all) = %+v, want stop with stopAll", p)
	}
	if _, err := parseArgs([]string{"stop", "--all", "--all"}); err == nil {
		t.Fatal("duplicate --all must be rejected")
	}
}

// TestParseArgsAllAcceptedAnywhere pins that --all, like the runtime flags,
// may appear in any position.
func TestParseArgsAllAcceptedAnywhere(t *testing.T) {
	p, err := parseArgs([]string{"--all", "stop"})
	if err != nil {
		t.Fatalf("parseArgs(--all stop): %v", err)
	}
	if p.action != "stop" || !p.stopAll {
		t.Fatalf("parseArgs(--all stop) = %+v", p)
	}
}

// TestWorkspaceSourceDefaultsToProjectRoot pins the P12 sealed-source rule: a
// zero-flag launch transfers the project the user is in, while an explicit
// WORKSPACE_DIR is never overridden.
func TestWorkspaceSourceDefaultsToProjectRoot(t *testing.T) {
	root := t.TempDir()
	pc := codebox.ProjectContext{Root: root, Name: "proj"}

	got := withProjectRootAsWorkspaceSource(codebox.Config{WorkspaceDir: "/configured"}, pc, nil)
	if got.WorkspaceDir != root {
		t.Fatalf("a zero-flag launch must use the project root, got %q", got.WorkspaceDir)
	}

	explicit := codebox.Config{WorkspaceDir: "/configured", WorkspaceDirSet: true}
	if got := withProjectRootAsWorkspaceSource(explicit, pc, nil); got.WorkspaceDir != "/configured" {
		t.Fatalf("an explicit source must be honoured, got %q", got.WorkspaceDir)
	}

	// Discovery failure leaves the value alone rather than guessing. This is
	// the case with NO explicit configuration, which is the one that would
	// otherwise be replaced by an empty root.
	unset := codebox.Config{WorkspaceDir: "/default-ish"}
	if got := withProjectRootAsWorkspaceSource(unset, pc, errDiscovery); got.WorkspaceDir != "/default-ish" {
		t.Fatalf("a discovery failure must not change the source, got %q", got.WorkspaceDir)
	}
	if got := withProjectRootAsWorkspaceSource(explicit, pc, errDiscovery); got.WorkspaceDir != "/configured" {
		t.Fatalf("a discovery failure must not change an explicit source, got %q", got.WorkspaceDir)
	}
}

func TestWorkspaceDirOverrideWarning(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	pc := codebox.ProjectContext{Root: root, Name: "proj"}

	// Diverging WORKSPACE_DIR surfaces the override and both paths.
	divergent := codebox.Config{WorkspaceDir: other, WorkspaceDirSet: true, WorkspaceDirEnv: "WORKSPACE_DIR"}
	warn := workspaceDirOverrideWarning(divergent, pc, nil)
	if !strings.Contains(warn, "WORKSPACE_DIR="+other) || !strings.Contains(warn, root) {
		t.Fatalf("expected override warning naming WORKSPACE_DIR, effective source, and project root, got %q", warn)
	}

	// Legacy PROJECT_DIR names PROJECT_DIR in the warning.
	legacy := codebox.Config{WorkspaceDir: other, WorkspaceDirSet: true, WorkspaceDirEnv: "PROJECT_DIR"}
	if got := workspaceDirOverrideWarning(legacy, pc, nil); !strings.Contains(got, "PROJECT_DIR="+other) {
		t.Fatalf("expected PROJECT_DIR in override warning, got %q", got)
	}

	// Matching override stays silent.
	matching := codebox.Config{WorkspaceDir: root + string(os.PathSeparator), WorkspaceDirSet: true, WorkspaceDirEnv: "WORKSPACE_DIR"}
	if got := workspaceDirOverrideWarning(matching, pc, nil); got != "" {
		t.Fatalf("matching WORKSPACE_DIR must stay silent, got %q", got)
	}

	// Unset override or discovery error stays silent.
	unset := codebox.Config{WorkspaceDir: other, WorkspaceDirSet: false}
	if got := workspaceDirOverrideWarning(unset, pc, nil); got != "" {
		t.Fatalf("unset override must stay silent, got %q", got)
	}
	if got := workspaceDirOverrideWarning(divergent, pc, errDiscovery); got != "" {
		t.Fatalf("discovery failure must stay silent, got %q", got)
	}
}

var errDiscovery = errors.New("not a project")

// TestProjectManifestSizesTheGuest pins the precedence for guest sizing: an
// exported variable beats the project manifest, which beats the built-in
// default. Without this, the resource answer the project setup records would
// be displayed by 'config explain' and then ignored at launch.
func TestProjectManifestSizesTheGuest(t *testing.T) {
	root := t.TempDir()
	pm := codebox.ProjectManifest{SchemaVersion: 1, Project: "p", CPUs: 6, MemoryMB: 12288}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
		t.Fatal(err)
	}
	base := codebox.Config{CPUs: codebox.DefaultSandboxCPUs, MemoryMB: codebox.DefaultSandboxMemoryMB}

	got, err := applyProjectSandboxResources(base, root)
	if err != nil {
		t.Fatalf("applyProjectSandboxResources: %v", err)
	}
	if got.CPUs != 6 || got.MemoryMB != 12288 {
		t.Fatalf("manifest sizing not applied: %d cpus / %d MB", got.CPUs, got.MemoryMB)
	}

	// A value the SDK cannot carry is an error, not a silent wrap. (Checked
	// before any environment variable is set: an exported value would mask
	// the manifest, which is the next case.)
	pm.CPUs = codebox.MaxSandboxCPUs + 1
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
		t.Fatal(err)
	}
	if _, err := applyProjectSandboxResources(base, root); err == nil {
		t.Fatal("an out-of-range manifest CPU count must be reported")
	}

	// An exported variable wins over the manifest, per variable.
	t.Setenv("CODEBOX_CPUS", "2")
	got, err = applyProjectSandboxResources(base, root)
	if err != nil {
		t.Fatal(err)
	}
	if got.CPUs != codebox.DefaultSandboxCPUs {
		t.Fatalf("an exported CPU count must win over the manifest, got %d", got.CPUs)
	}
	if got.MemoryMB != 12288 {
		t.Fatalf("the unset variable must still let the manifest through, got %d", got.MemoryMB)
	}

	// No manifest is the normal zero-flag state, not an error.
	empty, err := applyProjectSandboxResources(base, t.TempDir())
	if err != nil || empty.CPUs != base.CPUs {
		t.Fatalf("a project without a manifest must keep the defaults: %d cpus, err %v", empty.CPUs, err)
	}
}

func TestEnforceHostResourceLimits(t *testing.T) {
	for _, key := range []string{"CODEBOX_CPUS", "CODEBOX_MEMORY_MB"} {
		value, present := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if present {
				_ = os.Setenv(key, value)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}
	originalHostResources := detectHostResourcesFn
	hostResources := codebox.HostResources{CPUs: 1, MemoryMB: 6000}
	detectHostResourcesFn = func() (codebox.HostResources, error) { return hostResources, nil }
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })

	defaults := codebox.Config{CPUs: codebox.DefaultSandboxCPUs, MemoryMB: codebox.DefaultSandboxMemoryMB}
	got, err := enforceHostResourceLimits(defaults, t.TempDir())
	if err != nil {
		t.Fatalf("default sizing should fit after selecting the only CPU: %v", err)
	}
	if got.CPUs != 1 || got.MemoryMB != 4096 {
		t.Fatalf("single-choice/default sizing = %d CPUs / %d MiB, want 1 / 4096", got.CPUs, got.MemoryMB)
	}
	hostResources.MemoryMB = 4096
	got, err = enforceHostResourceLimits(defaults, t.TempDir())
	if err != nil || got.CPUs != 1 || got.MemoryMB != 3072 {
		t.Fatalf("low-memory defaults = %d CPUs / %d MiB, err=%v; want 1 / 3072", got.CPUs, got.MemoryMB, err)
	}
	hostResources.MemoryMB = 6000
	implicitRoot := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(implicitRoot), codebox.ProjectManifest{SchemaVersion: 1, Project: "implicit-defaults"}); err != nil {
		t.Fatal(err)
	}
	hostResources = codebox.HostResources{CPUs: 2, MemoryMB: 4096}
	got, err = enforceHostResourceLimits(defaults, implicitRoot)
	if err != nil || got.CPUs != 1 || got.MemoryMB != 3072 {
		t.Fatalf("small-host implicit defaults = %d CPUs / %d MiB, err=%v; want 1 / 3072", got.CPUs, got.MemoryMB, err)
	}
	hostResources = codebox.HostResources{CPUs: 8, MemoryMB: 16384}
	got, err = enforceHostResourceLimits(defaults, implicitRoot)
	if err != nil || got.CPUs != 2 || got.MemoryMB != 4096 {
		t.Fatalf("larger-host implicit defaults = %d CPUs / %d MiB, err=%v; want 2 / 4096", got.CPUs, got.MemoryMB, err)
	}
	implicitManifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(implicitRoot))
	if err != nil || implicitManifest.CPUs != 0 || implicitManifest.MemoryMB != 0 {
		t.Fatalf("host-adapted defaults were persisted: %+v, err=%v", implicitManifest, err)
	}
	hostResources = codebox.HostResources{CPUs: 1, MemoryMB: 6000}

	root := t.TempDir()
	manifest := codebox.ProjectManifest{SchemaVersion: 1, Project: "p", CPUs: 2, MemoryMB: 4096}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := enforceHostResourceLimits(defaults, root); err == nil || !strings.Contains(err.Error(), "dépasse la capacité détectée du poste") {
		t.Fatalf("over-cap manifest should be rejected, got %v", err)
	}
	t.Run("over-cap CPU environment value", func(t *testing.T) {
		t.Setenv("CODEBOX_CPUS", "5")
		if _, err := enforceHostResourceLimits(codebox.Config{CPUs: 5, MemoryMB: 4096}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "dépasse la capacité détectée du poste") {
			t.Fatalf("over-cap CPU environment value should be rejected, got %v", err)
		}
	})
	t.Run("over-cap memory environment value", func(t *testing.T) {
		t.Setenv("CODEBOX_MEMORY_MB", "10G")
		if _, err := enforceHostResourceLimits(codebox.Config{CPUs: 1, MemoryMB: 10240}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "dépasse la capacité détectée du poste") {
			t.Fatalf("over-cap memory environment value should be rejected, got %v", err)
		}
	})
}

func TestRuntimeUsesMicrosandbox(t *testing.T) {
	t.Setenv("RUNTIME", "agent-vm")
	if runtimeUsesMicrosandbox("", codebox.RuntimeMicrosandbox) {
		t.Fatal("environment runtime should override the manifest")
	}
	if !runtimeUsesMicrosandbox("microsandbox", codebox.RuntimeAgentVM) {
		t.Fatal("explicit runtime flag should override the environment")
	}
	t.Setenv("RUNTIME", "")
	if !runtimeUsesMicrosandbox("", codebox.RuntimeMicrosandbox) {
		t.Fatal("manifest runtime should be used when the environment is unset")
	}
}

// TestProjectManifestSelectsRuntimeAndIsolation pins that the two choices the
// project setup records are actually applied at launch, with the documented
// precedence: flag > exported variable > project manifest > built-in default.
// Before this, they were displayed by 'config explain' and ignored by the
// runtime.
func TestProjectManifestSelectsRuntimeAndIsolation(t *testing.T) {
	// applyIsolation reads the ambient variable before this test sets its own
	// value; do not let a developer shell's ISOLATION alter the manifest case.
	t.Setenv("ISOLATION", "")
	root := t.TempDir()
	pm := codebox.ProjectManifest{SchemaVersion: 1, Runtime: "agent-vm", Isolation: "backend"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
		t.Fatal(err)
	}
	runtimeChoice, isolationChoice := projectRuntimeIsolation(root)
	if runtimeChoice != codebox.RuntimeAgentVM || isolationChoice != codebox.IsolationBackend {
		t.Fatalf("manifest choices = %q / %q", runtimeChoice, isolationChoice)
	}

	// A project value beats the built-in default.
	got, err := applyIsolation(codebox.Config{Isolation: codebox.IsolationFull}, "", isolationChoice)
	if err != nil {
		t.Fatalf("applyIsolation: %v", err)
	}
	if got.Isolation != codebox.IsolationBackend {
		t.Fatalf("isolation = %q, want the project's choice", got.Isolation)
	}

	// An exported variable beats the project value.
	t.Setenv("ISOLATION", string(codebox.IsolationFull))
	got, err = applyIsolation(codebox.Config{Isolation: codebox.IsolationFull}, "", isolationChoice)
	if err != nil {
		t.Fatal(err)
	}
	if got.Isolation != codebox.IsolationFull {
		t.Fatalf("isolation = %q, want the exported value to win", got.Isolation)
	}

	// An explicit flag beats both.
	t.Setenv("ISOLATION", string(codebox.IsolationFull))
	got, err = applyIsolation(codebox.Config{Isolation: codebox.IsolationFull}, "backend", codebox.IsolationFull)
	if err != nil {
		t.Fatal(err)
	}
	if got.Isolation != codebox.IsolationBackend {
		t.Fatalf("isolation = %q, want the flag to win", got.Isolation)
	}

	// A hand-edited or legacy manifest naming an unknown/removed runtime is reported, not ignored.
	for _, unsupported := range []string{"podman", "tart"} {
		pm.Runtime = unsupported
		if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), pm); err != nil {
			t.Fatal(err)
		}
		runtimeChoice, _ = projectRuntimeIsolation(root)
		if _, err := codebox.ResolveRuntime("", string(runtimeChoice)); err == nil {
			t.Fatalf("unsupported runtime %q in the manifest must be reported at launch", unsupported)
		}
	}

	// No manifest is the normal zero-flag state.
	runtimeChoice, isolationChoice = projectRuntimeIsolation(t.TempDir())
	if runtimeChoice != "" || isolationChoice != "" {
		t.Fatalf("a project without a manifest must yield no preference, got %q / %q", runtimeChoice, isolationChoice)
	}
}

func TestUsageHidesAdvancedAndLegacyCommands(t *testing.T) {
	out := captureStdout(t, func() { usage() })
	for _, hidden := range []string{"\n  secrets ", "\n  import ", "\n  models ", "\n  stats ", "\n  update ", "\n  ports ", "--tart", "Tart"} {
		if strings.Contains(out, hidden) {
			t.Errorf("default usage() must hide %q, got:\n%s", hidden, out)
		}
	}
}

// TestUsageIsWrittenForV1 pins the v1 help (#767): it names both agents,
// keeps every command reachable, and leaves expert jargon out or in the
// advanced block at the end.
func TestUsageIsWrittenForV1(t *testing.T) {
	out := captureStdout(t, func() { usage() })
	for _, want := range []string{"OpenCode ou Pi", "--harness", "--browser", "--no-browser", "Options avancées"} {
		if !strings.Contains(out, want) {
			t.Errorf("usage() must mention %q, got:\n%s", want, out)
		}
	}
	for name := range actionNames {
		if !strings.Contains(out, "\n  "+name+" ") {
			t.Errorf("usage() must list the %q command, got:\n%s", name, out)
		}
	}
	for _, jargon := range []string{"mode historique", "acknowledge-guest-credentials", "Agent Client Protocol", "sandbox OpenCode"} {
		if strings.Contains(out, jargon) {
			t.Errorf("usage() must not say %q, got:\n%s", jargon, out)
		}
	}
	advanced := strings.Index(out, "Options avancées")
	for _, expert := range []string{"--runtime", "--isolation", "--network", "RUNTIME", "ISOLATION", "\n  acp ", "\n  recreate "} {
		if i := strings.Index(out, expert); i < advanced {
			t.Errorf("%q must appear only in the advanced block, got:\n%s", expert, out)
		}
	}
}

// TestUsageDoesNotAdvertiseSetup: the reconfiguration wizard stays callable
// but is no longer advertised by the help (#614).
func TestUsageDoesNotAdvertiseSetup(t *testing.T) {
	out := captureStdout(t, func() { usage() })
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "  setup") {
			t.Errorf("usage() must not list setup, got line %q", line)
		}
	}
	if strings.Contains(out, "codebox setup") {
		t.Errorf("usage() must not point to 'codebox setup', got:\n%s", out)
	}
	if _, err := parseArgs([]string{"setup", "--check-complete"}); err != nil {
		t.Errorf("setup must stay invocable: %v", err)
	}
}

// TestRemovedCommandsAreUnknown checks that commands removed from the CLI
// are rejected as unknown arguments. Later removal tickets add their command here.
func TestRemovedCommandsAreUnknown(t *testing.T) {
	for _, name := range []string{"models", "stats", "import", "update", "ports", "mcp", "secrets"} {
		t.Run(name, func(t *testing.T) {
			_, err := parseArgs([]string{name})
			if err == nil || !strings.Contains(err.Error(), "Argument inconnu") {
				t.Fatalf("parseArgs(%q) error = %v, want Argument inconnu", name, err)
			}
		})
	}
}

func TestParseArgsHarnessRuntimeFlags(t *testing.T) {
	for _, tc := range []struct {
		args             []string
		harness, runtime string
	}{
		{[]string{"--harness", "pi"}, "pi", ""},
		{[]string{"start", "--harness=opencode"}, "opencode", ""},
		{[]string{"--runtime", "microsandbox"}, "", "--microsandbox"},
		{[]string{"--runtime=microsandbox", "start"}, "", "--microsandbox"},
		{[]string{"--runtime=microsandbox", "--microsandbox"}, "", "--microsandbox"},
		{[]string{"--harness=pi", "--runtime", "microsandbox"}, "pi", "--microsandbox"},
	} {
		p, err := parseArgs(tc.args)
		if err != nil {
			t.Fatalf("parseArgs(%v): %v", tc.args, err)
		}
		if p.harness != tc.harness || p.runtime != tc.runtime {
			t.Fatalf("parseArgs(%v) = harness %q runtime %q, want %q %q", tc.args, p.harness, p.runtime, tc.harness, tc.runtime)
		}
	}
	for _, bad := range [][]string{
		{"--harness"}, {"--harness="}, {"--harness", "claude"}, {"--harness=Pi"},
		{"--harness=pi", "--harness=opencode"},
		{"--runtime"}, {"--runtime="}, {"--runtime", "foo"}, {"--runtime=tart"},
		{"--runtime", "agent-vm", "--microsandbox"},
	} {
		if _, err := parseArgs(bad); err == nil {
			t.Fatalf("parseArgs(%v) should fail", bad)
		}
	}
	// A pair valid on every OS reaches the existing conflict message, in both orders.
	for _, args := range [][]string{{"--agent-vm", "--runtime=microsandbox"}, {"--runtime=microsandbox", "--agent-vm"}} {
		if _, err := parseArgs(args); err == nil || !strings.Contains(err.Error(), "Sélectionnez exactement un runtime") {
			t.Fatalf("parseArgs(%v) = %v, want the runtime conflict message", args, err)
		}
	}
}

func TestBrowserFlag(t *testing.T) {
	p, err := parseArgs([]string{"--browser"})
	if err != nil || !p.browser {
		t.Fatalf("parseArgs(--browser) = %+v, %v; want browser set", p, err)
	}
	if p, _ := parseArgs(nil); p.browser {
		t.Fatal("browser set without --browser")
	}

	for _, in := range [][]string{nil, {"chrome-devtools"}, {"chrome-devtools", "other"}} {
		got, err := applyBrowserFlag(slices.Clone(in), true, codebox.HarnessOpenCode, true)
		if err != nil {
			t.Fatalf("applyBrowserFlag(%v): %v", in, err)
		}
		n := 0
		for _, id := range got {
			if id == "chrome-devtools" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("applyBrowserFlag(%v) = %v; want chrome-devtools exactly once", in, got)
		}
	}
	if got, err := applyBrowserFlag([]string{"x"}, false, codebox.HarnessPi, false); err != nil || len(got) != 1 {
		t.Fatalf("without --browser: got %v, %v; want selection unchanged", got, err)
	}
	if got, err := applyBrowserFlag(nil, true, codebox.HarnessPi, true); err != nil || !slices.Contains(got, "chrome-devtools") {
		t.Fatalf("Pi on Microsandbox: got %v, %v; want chrome-devtools accepted", got, err)
	}
	if _, err := applyBrowserFlag(nil, true, codebox.HarnessOpenCode, false); err == nil || !strings.Contains(err.Error(), "agent-vm") {
		t.Fatalf("agent-vm: got %v; want a refusal naming agent-vm", err)
	}
}

func TestResolveHarnessFlagWins(t *testing.T) {
	t.Setenv("CODEBOX_HARNESS", "opencode")
	root := t.TempDir()
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	got, err := resolveHarnessSelection("pi", root)
	if err != nil || got != codebox.HarnessPi {
		t.Fatalf("flag pi: got %q, %v; want pi", got, err)
	}
	got, err = resolveHarnessSelection("", root)
	if err != nil || got != codebox.HarnessOpenCode {
		t.Fatalf("no flag: got %q, %v; want opencode", got, err)
	}
}

// A manifest that still carries the legacy `secrets` block must keep loading
// on the launch path once the gateway wiring is gone (#712).
func TestLaunchReadsManifestWithLegacySecretsBlock(t *testing.T) {
	root := t.TempDir()
	path := codebox.ProjectManifestPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{"schemaVersion":7,"runtime":"microsandbox","isolation":"full",` +
		`"secrets":{"projectId":"22222222-2222-4222-8222-222222222222",` +
		`"bindings":[{"component":".env","name":"API_KEY","destinations":["api.example.com"]}]}}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	// projectRuntimeIsolation returns "" on any load error; "full" is not the
	// default, so a match proves the file was read.
	rt, iso := projectRuntimeIsolation(root)
	if rt != codebox.RuntimeMicrosandbox || iso != codebox.IsolationFull {
		t.Fatalf("manifest with a secrets block did not load: %q / %q", rt, iso)
	}
	var configured bool
	var err error
	stderr := captureStderr(t, func() {
		configured, _, err = offerProjectInitWithReader(root, parsedArgs{action: "start"}, nil, false)
	})
	if !configured || err != nil || strings.Contains(stderr, "illisible") {
		t.Fatalf("launch must accept the manifest: configured=%v err=%v stderr=%q", configured, err, stderr)
	}
}
