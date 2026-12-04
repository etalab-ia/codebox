package codebox

import (
	"context"
	"os"
	"strings"
	"testing"
)

// The git-hooks asset must be part of every guest start script, whatever the
// isolation, MCP profile or harness, and the trailer values plus the git
// activation must reach the guest environment.
func TestStartScriptInstallsGitHooks(t *testing.T) {
	variants := []struct {
		name    string
		iso     Isolation
		mcpIDs  []string
		harness Harness
	}{
		{"OpenCode backend", IsolationBackend, nil, HarnessOpenCode},
		{"OpenCode full", IsolationFull, nil, HarnessOpenCode},
		{"OpenCode browser", IsolationFull, []string{"chrome-devtools"}, HarnessOpenCode},
		{"OpenCode browser backend", IsolationBackend, []string{"chrome-devtools"}, HarnessOpenCode},
		{"Pi full", IsolationFull, nil, HarnessPi},
	}
	for _, tt := range variants {
		if script := msbStartScriptFor(tt.iso, tt.mcpIDs, tt.harness); !strings.Contains(script, gitHooksScript) {
			t.Errorf("%s: start script does not install the git hooks asset", tt.name)
		}
	}
	if script := msbStartScriptFor(IsolationFull, nil, HarnessOpenCode); strings.Count(script, gitHooksScript) != 1 {
		t.Errorf("start script installs the asset more than once")
	}

	client := &fakeMSBClient{}
	m := newTestMicrosandbox(t, client)
	m.cfg.CodeboxVersion = "v1.2.3"
	m.OpenCodeOverlay = ManagedOverlay{Model: "albert/x"}

	for _, harness := range []Harness{HarnessOpenCode, HarnessPi} {
		m.cfg.Harness = harness
		env := m.sandboxEnv()
		if env["CODEBOX_TRAILER_VERSION"] != "v1.2.3" || env["CODEBOX_TRAILER_AGENT"] != harness.DisplayName() || env["CODEBOX_TRAILER_MODEL"] != "albert/x" {
			t.Errorf("%s sandboxEnv missing trailers: %v", harness, env)
		}
		if env["GIT_CONFIG_COUNT"] != "1" || env["GIT_CONFIG_KEY_0"] != "core.hooksPath" || env["GIT_CONFIG_VALUE_0"] != guestGitHooksDir {
			t.Errorf("%s sandboxEnv misses the git activation: %v", harness, env)
		}
	}

	// nextStartEnv carries the trailer values but not the activation: an
	// existing sandbox whose start script predates the hooks must not get a
	// core.hooksPath pointing at a directory whose hooks were never installed
	// (that would turn off the repo's own hooks).
	m.cfg.Harness = HarnessOpenCode
	next := m.nextStartEnv()
	if next["CODEBOX_TRAILER_VERSION"] != "v1.2.3" || next["CODEBOX_TRAILER_MODEL"] != "albert/x" {
		t.Errorf("nextStartEnv drops the trailer values: %v", next)
	}
	for _, key := range []string{"GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0"} {
		if _, ok := next[key]; ok {
			t.Errorf("nextStartEnv must not hold the git activation (%s): %v", key, next)
		}
	}
}

// The agent-vm guest gets the hooks once per start, through sudo with the
// trailer values as environment, and the 0600 secrets env keeps the git
// activation so every guest git invocation runs the hooks.
func TestAgentVMInstallsGitHooks(t *testing.T) {
	r := &fakeRunner{onRun: func(name string, args []string) ExecResult {
		return ExecResult{ExitCode: 0}
	}}
	a := newTestAgentVM(t, r)
	a.Config.CodeboxVersion = "v1.2.3"
	a.Config.Harness = HarnessOpenCode
	a.OpenCodeOverlay = ManagedOverlay{Model: "albert/x"}

	// The trailers travel as sudo environment, once per start, with the
	// asset body as the command; the Pi launch path builds the same call.
	if err := a.configureGuestGitIdentity(context.Background()); err != nil {
		t.Fatalf("configureGuestGitIdentity: %v", err)
	}
	if !r.hasCall("git config --global user.name 'codebox (AI agent)'") {
		t.Fatalf("identity step missing: %v", r.calls)
	}
	if !r.hasCall("sudo -n env") {
		t.Fatalf("expected a sudo env call, got: %v", r.calls)
	}
	for _, want := range []string{
		"CODEBOX_TRAILER_AGENT=OpenCode",
		"CODEBOX_TRAILER_MODEL=albert/x",
		"CODEBOX_TRAILER_VERSION=v1.2.3",
	} {
		if !r.hasCall(want) {
			t.Fatalf("missing %q in calls: %v", want, r.calls)
		}
	}
	if !r.hasCall("codebox_gh_hooks_dir") {
		t.Fatalf("the git-hooks asset body was not run after identity setup: %v", r.calls)
	}

	// The values and the activation ride in the 0600 env file the guest
	// sources, so the hooks stay active for the TUI and any guest git call.
	path, err := a.writeSecretsEnv(a.StageDir(), map[string]string{"ALBERT_API_KEY": "key"})
	if err != nil {
		t.Fatalf("writeSecretsEnv: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{
		"GIT_CONFIG_COUNT='1'",
		"GIT_CONFIG_KEY_0='core.hooksPath'",
		"GIT_CONFIG_VALUE_0='" + guestGitHooksDir + "'",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("env file misses %s: %q", want, content)
		}
	}
}
