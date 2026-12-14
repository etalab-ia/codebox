package codebox

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestBrowserMCPOverlayUsesPinnedGuestLocalCommands(t *testing.T) {
	content, err := ComposeConfigContent(ManagedOverlay{MCPConnectors: []string{"playwright", "chrome-devtools"}})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		MCP map[string]struct {
			Type    string   `json:"type"`
			Command []string `json:"command"`
			Enabled bool     `json:"enabled"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(content), &config); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"chrome-devtools": {
			"chrome-devtools-mcp",
			"--browserUrl", "http://127.0.0.1:9222",
			"--no-usage-statistics",
			"--no-performance-crux",
		},
	}
	for name, command := range want {
		got, ok := config.MCP[name]
		if !ok || got.Type != "local" || !got.Enabled || strings.Join(got.Command, "\x00") != strings.Join(command, "\x00") {
			t.Errorf("%s config = %+v", name, got)
		}
	}
	if _, ok := config.MCP["playwright"]; ok {
		t.Fatal("withdrawn playwright must stay inactive: no managed entry")
	}
	if strings.Contains(content, "latest") {
		t.Fatal("browser MCP config contains a floating package reference")
	}
	if _, ok := config.MCP["data-gouv"]; ok {
		t.Fatal("withdrawn data-gouv must stay inactive: no managed entry")
	}
}

func TestDefaultMicrosandboxImageIsDigestPinned(t *testing.T) {
	if strings.Contains(msbImage, ":latest") || !strings.Contains(msbImage, "@sha256:") {
		t.Fatalf("default Microsandbox image is floating: %q", msbImage)
	}
	digest := strings.TrimPrefix(msbImage[strings.LastIndex(msbImage, "@sha256:"):], "@sha256:")
	if !isSHA256(digest) {
		t.Fatalf("default Microsandbox image has an invalid digest: %q", digest)
	}
}

func TestMCPSelectionRefusesDataGouvAndComposesOnlyTheBrowser(t *testing.T) {
	if _, err := ValidateMCPNewSelection([]string{"chrome-devtools", "data-gouv"}); err == nil || !strings.Contains(err.Error(), RemovedMCPIDs["data-gouv"]) {
		t.Fatalf("a new data-gouv selection must be refused with its removal reason, got %v", err)
	}
	ids, err := ValidateMCPNewSelection([]string{"chrome-devtools"})
	if err != nil || strings.Join(ids, ",") != "chrome-devtools" {
		t.Fatalf("browser MCP selection = %v, %v", ids, err)
	}
	content, err := ComposeConfigContent(ManagedOverlay{MCPConnectors: ids})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		MCP map[string]map[string]any `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(content), &config); err != nil {
		t.Fatal(err)
	}
	if len(config.MCP) != 1 || config.MCP["chrome-devtools"]["type"] != "local" {
		t.Fatalf("browser MCP overlay = %#v", config.MCP)
	}
}

func TestBrowserMCPsHavePinnedPackageVersions(t *testing.T) {
	for _, connector := range BrowserMCPs() {
		if connector.Package == "" || connector.Version == "" || strings.Contains(connector.Version, "latest") {
			t.Errorf("browser MCP is not version-pinned: %+v", connector)
		}
	}
}

// The browser MCP server ships with Google usage statistics and CrUX trace-URL
// reporting enabled by default, and checks the npm registry for updates on
// start. Each opt-out is asserted separately so dropping one fails for its own
// reason rather than under a shared "command changed" message (#370).
func TestBrowserMCPDisablesUpstreamTelemetryAndUpdateChecks(t *testing.T) {
	content, err := ComposeConfigContent(ManagedOverlay{MCPConnectors: []string{"chrome-devtools"}})
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		MCP map[string]struct {
			Command []string `json:"command"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(content), &config); err != nil {
		t.Fatal(err)
	}
	command := config.MCP["chrome-devtools"].Command
	if len(command) == 0 {
		t.Fatal("chrome-devtools has no composed command")
	}
	for _, flag := range []string{"--no-usage-statistics", "--no-performance-crux"} {
		if !slices.Contains(command, flag) {
			t.Errorf("chrome-devtools command %v must carry %s: upstream enables it by default", command, flag)
		}
	}

	m := newTestMicrosandbox(t, &fakeMSBClient{})
	m.OpenCodeOverlay.MCPConnectors = []string{"chrome-devtools"}
	spec := m.sandboxSpec(nil)
	if spec.Env[msbBrowserMCPNoUpdateChecksEnv] != "1" {
		t.Errorf("guest env %s = %q, want \"1\"", msbBrowserMCPNoUpdateChecksEnv, spec.Env[msbBrowserMCPNoUpdateChecksEnv])
	}
	// A guest without the browser tool must not carry the browser env at all,
	// so the opt-out cannot silently become an unconditional guest setting.
	plain := newTestMicrosandbox(t, &fakeMSBClient{})
	if _, present := plain.sandboxSpec(nil).Env[msbBrowserMCPNoUpdateChecksEnv]; present {
		t.Error("a project without the browser MCP must not receive the browser telemetry env")
	}
}

// Pi reads its own mcp.json since 1.6.0, so a Pi guest selects the same browser
// image and must start Chromium through the same DevTools fragment — but keeps
// Pi's prep: no OpenCode CLI, no apt or Node installs. Without the browser, a
// Pi guest stays on the standard image and never mentions Chromium.
func TestPiBrowserSelectionUsesBrowserImageAndStartsChromium(t *testing.T) {
	m := newTestMicrosandbox(t, &fakeMSBClient{})
	m.cfg.Harness = HarnessPi
	m.OpenCodeOverlay = albertOverlay()
	m.OpenCodeOverlay.MCPConnectors = []string{"chrome-devtools"}
	spec := m.sandboxSpec(nil)
	if spec.Image != msbBrowserImage {
		t.Fatalf("Pi browser selection image = %q, want %q", spec.Image, msbBrowserImage)
	}
	if !strings.Contains(spec.StartScript, "chromium --headless") || !strings.Contains(spec.StartScript, "--remote-debugging-port=9222") {
		t.Fatalf("Pi browser start script does not start Chromium:\n%s", spec.StartScript)
	}
	if strings.Contains(spec.StartScript, "@opencode/cli@") {
		t.Fatalf("Pi browser start script installs OpenCode instead of Pi:\n%s", spec.StartScript)
	}
	if strings.Contains(spec.StartScript, "browser-guest-prep") {
		t.Fatalf("Pi browser start script drags in the OpenCode browser prep:\n%s", spec.StartScript)
	}
	if spec.Env[msbBrowserMCPIDsEnv] != "chrome-devtools" || spec.Env[msbBrowserMCPFingerprintEnv] == "" {
		t.Fatalf("Pi browser selection misses the browser env: %v", spec.Env)
	}

	plain := newTestMicrosandbox(t, &fakeMSBClient{})
	plain.cfg.Harness = HarnessPi
	plain.OpenCodeOverlay = albertOverlay()
	p := plain.sandboxSpec(nil)
	if p.Image != msbImage {
		t.Fatalf("Pi without the browser image = %q, want %q", p.Image, msbImage)
	}
	if strings.Contains(p.StartScript, "chromium") {
		t.Fatalf("Pi without the browser starts Chromium:\n%s", p.StartScript)
	}
	if p.Env[msbBrowserMCPIDsEnv] != "" {
		t.Fatalf("Pi without the browser carries the browser env: %v", p.Env)
	}
}

func TestBrowserSelectionUsesPinnedGuestProfileAndLoopbackDevTools(t *testing.T) {
	m := newTestMicrosandbox(t, &fakeMSBClient{})
	m.OpenCodeOverlay.MCPConnectors = []string{"chrome-devtools"}
	spec := m.sandboxSpec(nil)
	if spec.Image != msbBrowserImage || !strings.Contains(spec.Image, "@sha256:") {
		t.Fatalf("browser selection image = %q, want digest-pinned %q", spec.Image, msbBrowserImage)
	}
	if spec.Env["CODEBOX_BROWSER_MCP_PACKAGES"] != "chrome-devtools-mcp@1.10.1" {
		t.Fatalf("selected browser package env = %q", spec.Env["CODEBOX_BROWSER_MCP_PACKAGES"])
	}
	if spec.Env[msbBrowserMCPFingerprintEnv] == "" || spec.Env["CODEBOX_BROWSER_PROFILE"] == "" {
		t.Fatal("browser profile and install fingerprint must be set")
	}
	if !strings.Contains(spec.StartScript, "--remote-debugging-address=127.0.0.1") || !strings.Contains(spec.StartScript, "--remote-debugging-port=9222") {
		t.Fatal("Chrome DevTools must start Chromium on guest loopback")
	}
	if strings.Contains(spec.StartScript, "--remote-debugging-address=0.0.0.0") {
		t.Fatal("Chrome DevTools must not listen on guest network interfaces")
	}
	if _, mapped := msbPortMappings(IsolationFull)[9222]; mapped {
		t.Fatal("the guest DevTools port must not be exposed through host port mapping")
	}
	if strings.Contains(spec.StartScript, "latest") {
		t.Fatal("browser guest start script contains a floating version")
	}
	m.OpenCodeOverlay.MCPConnectors = nil
	defaultSpec := m.sandboxSpec(nil)
	if defaultSpec.Image == msbBrowserImage {
		t.Fatal("a selection without a browser MCP must keep the default guest image")
	}
	if defaultSpec.Env[msbBrowserMCPIDsEnv] != "" || defaultSpec.Env[msbBrowserMCPPackagesEnv] != "" {
		t.Fatalf("a selection without a browser MCP must not install browser packages: env=%v", defaultSpec.Env)
	}
}

func TestBrowserGuestTrustsMicrosandboxProxyCAWithoutBypass(t *testing.T) {
	m := newTestMicrosandbox(t, &fakeMSBClient{})
	m.OpenCodeOverlay.MCPConnectors = []string{"chrome-devtools"}
	spec := m.sandboxSpec(nil)

	if !strings.Contains(spec.StartScript, "libnss3-tools") {
		t.Fatal("browser guest prep must install libnss3-tools (certutil) for Chromium NSS trust")
	}
	for _, want := range []string{"/.msb/tls/ca.pem", "/.msb/tls/host-cas.pem", ".pki/nssdb", "certutil -d \"sql:$nssdb\" -A -t \"C,,\""} {
		if !strings.Contains(spec.StartScript, want) {
			t.Fatalf("browser start script missing NSS CA trust step %q", want)
		}
	}
	if strings.Contains(spec.StartScript, "--ignore-certificate-errors") {
		t.Fatal("guest Chromium must never disable certificate verification")
	}
	nssIdx := strings.Index(spec.StartScript, "/.msb/tls/ca.pem")
	chromiumIdx := strings.Index(spec.StartScript, "chromium --headless")
	if nssIdx < 0 || chromiumIdx < 0 || nssIdx > chromiumIdx {
		t.Fatalf("NSS CA import (%d) must run before launching Chromium (%d)", nssIdx, chromiumIdx)
	}
}

func TestBrowserGuestProfileChangeRequiresExplicitRecreation(t *testing.T) {
	m := newTestMicrosandbox(t, &fakeMSBClient{exists: true, status: "running"})
	if m.Probe == nil {
		m.Probe = func(context.Context, string, string, string) HealthProbe { return HealthProbe{Healthy: true} }
	}
	applied := m.desiredState(true, nil, nil).toState()
	m.OpenCodeOverlay.MCPConnectors = []string{"chrome-devtools"}
	desired := m.desiredState(true, nil, nil)
	if desired.Image != msbBrowserImage || desired.GuestProfile == "" {
		t.Fatalf("browser desired profile = image %q, profile %q", desired.Image, desired.GuestProfile)
	}
	facts, err := m.reconcileFacts(context.Background(), &applied, desired)
	if err != nil {
		t.Fatalf("reconcileFacts: %v", err)
	}
	if !facts.CreationFixedChanged || !PlanReconcile(&applied, desired, facts).NeedsRecreate() {
		t.Fatal("switching an existing default guest to the browser profile must require explicit recreation")
	}
}

func TestBrowserReadinessRequiresMatchingToolInstallFingerprint(t *testing.T) {
	if !strings.Contains(msbGuestPrepareProbe, msbBrowserMCPMarker) || !strings.Contains(msbGuestPrepareProbe, msbBrowserMCPFingerprintEnv) {
		t.Fatal("guest readiness probe must compare browser install marker with desired fingerprint")
	}
	remoteOnly := browserMCPFingerprint([]string{"data-gouv"})
	both := browserMCPFingerprint([]string{"data-gouv", "chrome-devtools"})
	if remoteOnly != "" || both == "" {
		t.Fatalf("browser install fingerprint must be empty without a browser selection and nonempty with one: %q / %q", remoteOnly, both)
	}
}
