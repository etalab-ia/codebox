package codebox

import (
	"encoding/json"
	"strings"
	"testing"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func TestParseNetworkMode(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want NetworkMode
	}{
		{"", NetworkModeStrict},
		{"strict", NetworkModeStrict},
		{"  STRICT ", NetworkModeStrict},
		{"registries", NetworkModeRegistries},
		{"open", NetworkModeOpen},
	}
	for _, tc := range cases {
		got, err := ParseNetworkMode(tc.raw)
		if err != nil {
			t.Fatalf("ParseNetworkMode(%q) error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ParseNetworkMode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if _, err := ParseNetworkMode("public"); err == nil {
		t.Fatal("ParseNetworkMode(\"public\") should fail closed")
	}
}

func TestMSBNetworkConfigStrictIsDefaultDenyAllowlist(t *testing.T) {
	t.Parallel()

	dests := msbStrictAllowedDestinations(
		[]InferenceProvider{
			{Kind: ProviderAlbert, BaseURL: "https://albert.api.etalab.gouv.fr/v1"},
			{Kind: ProviderOpenAICompatible, BaseURL: "https://llm.example.gouv.fr:8443/v1"},
			{Kind: ProviderLocal, LocalPort: 11434},
		},
		[]msbSecretBinding{
			{
				GuestEnv:            "GITHUB_TOKEN",
				AllowHosts:          []string{"github.com", "api.github.com", "*.internal.example.gouv.fr"},
				AllowPlaceholderFor: []string{"uploads.github.com"},
			},
			// Unsafe/broad patterns must be rejected and never open public/private/host groups.
			{
				GuestEnv:   "BAD",
				AllowHosts: []string{"*", "public", "private", "metadata", "169.254.169.254", "127.0.0.1", "10.0.0.1", "*.com"},
			},
		},
		[]string{"data-gouv"},
	)

	cfg := msbNetworkConfigFor(NetworkModeStrict, dests, 11434, nil)
	if cfg.DefaultEgress != msb.PolicyActionDeny {
		t.Fatalf("DefaultEgress = %q, want %q", cfg.DefaultEgress, msb.PolicyActionDeny)
	}
	if cfg.DisableStrict {
		t.Fatal("strict hostname enforcement must remain enabled")
	}

	gotRules := make(map[string]string)
	for _, r := range cfg.Rules {
		switch r.Destination {
		case string(msb.NetworkProfilePublic), string(msb.NetworkProfilePrivate), "*", "loopback", "link-local", "metadata", "169.254.169.254", "127.0.0.1", "10.0.0.1", ".com":
			t.Fatalf("strict policy emitted forbidden broad/non-public rule: %+v", r)
		}
		gotRules[r.Destination] = r.Port
	}

	want := map[string]string{
		"albert.api.etalab.gouv.fr":    "443",
		"llm.example.gouv.fr":          "8443",
		"github.com":                   "443",
		"api.github.com":               "443",
		"uploads.github.com":           "443",
		".internal.example.gouv.fr":    "443",
		"mcp.data.gouv.fr":             "443",
		string(msb.NetworkProfileHost): "11434",
	}
	for host, port := range want {
		if gotRules[host] != port {
			t.Fatalf("strict policy rule[%q] = %q, want %q (all rules: %+v)", host, gotRules[host], port, cfg.Rules)
		}
	}
	// Package registries must NOT be present in strict mode.
	for _, forbidden := range []string{"registry.npmjs.org", "proxy.golang.org", "pypi.org"} {
		if _, present := gotRules[forbidden]; present {
			t.Fatalf("strict policy unexpectedly allowed registry %q", forbidden)
		}
	}
}

func TestMSBNetworkConfigRegistriesAndOpenModes(t *testing.T) {
	t.Parallel()

	dests := msbStrictAllowedDestinations(nil, nil, nil)
	regCfg := msbNetworkConfigFor(NetworkModeRegistries, dests, 0, nil)
	if regCfg.DefaultEgress != msb.PolicyActionDeny {
		t.Fatalf("registries DefaultEgress = %q, want deny", regCfg.DefaultEgress)
	}
	seen := make(map[string]bool)
	for _, r := range regCfg.Rules {
		if r.Destination == string(msb.NetworkProfilePublic) || r.Destination == "*" {
			t.Fatalf("registries mode must not open broad public profile: %+v", r)
		}
		seen[r.Destination] = true
	}
	for _, expected := range []string{"albert.api.etalab.gouv.fr", "registry.npmjs.org", "proxy.golang.org", "pypi.org", "dl-cdn.alpinelinux.org"} {
		if !seen[expected] {
			t.Fatalf("registries mode missing %q", expected)
		}
	}

	openCfg := msbNetworkConfigFor(NetworkModeOpen, dests, 0, nil)
	if openCfg.DefaultEgress != msb.PolicyActionDeny {
		t.Fatalf("open mode must still deny-by-default non-public destinations (private/metadata), got %q", openCfg.DefaultEgress)
	}
	hasPublic := false
	for _, r := range openCfg.Rules {
		if r.Destination == string(msb.NetworkProfilePublic) && r.Action == msb.PolicyActionAllow {
			hasPublic = true
		}
		if r.Destination == string(msb.NetworkProfilePrivate) || r.Destination == "metadata" {
			t.Fatalf("open mode must never allow private/metadata: %+v", r)
		}
	}
	if !hasPublic {
		t.Fatalf("open mode missing public profile rule: %+v", openCfg.Rules)
	}
}

func TestOpenCodeWebToolsDeniedByDefaultAndAllowedOnlyInOpenMode(t *testing.T) {
	t.Parallel()

	checkPermissions := func(raw string, wantEffect string) {
		t.Helper()
		var doc struct {
			Permissions []struct {
				Action string `json:"action"`
				Effect string `json:"effect"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatalf("unmarshal composed config: %v", err)
		}
		found := map[string]string{}
		for _, p := range doc.Permissions {
			if p.Action == "webfetch" || p.Action == "websearch" {
				found[p.Action] = p.Effect
			}
		}
		for _, action := range []string{"webfetch", "websearch"} {
			if found[action] != wantEffect {
				t.Fatalf("permission %q effect = %q, want %q", action, found[action], wantEffect)
			}
		}
	}

	// Default strict mode denies webfetch & websearch.
	strictContent, err := ComposeConfigContent(ManagedOverlay{})
	if err != nil {
		t.Fatalf("ComposeConfigContent(strict): %v", err)
	}
	checkPermissions(strictContent, "deny")

	// Open mode allows webfetch & websearch.
	openContent, err := ComposeConfigContent(ManagedOverlay{AllowWebTools: true})
	if err != nil {
		t.Fatalf("ComposeConfigContent(open): %v", err)
	}
	checkPermissions(openContent, "allow")
}

func TestLoadConfigNetworkModeAndReconcileDrift(t *testing.T) {
	t.Parallel()

	cfg := LoadConfig(func(k string) (string, bool) {
		if k == "CODEBOX_NETWORK_MODE" {
			return "registries", true
		}
		return "", false
	})
	if cfg.NetworkModeErr != nil || cfg.NetworkMode != NetworkModeRegistries {
		t.Fatalf("got mode=%q err=%v, want registries/nil", cfg.NetworkMode, cfg.NetworkModeErr)
	}

	badCfg := LoadConfig(func(k string) (string, bool) {
		if k == "CODEBOX_NETWORK_MODE" {
			return "invalid", true
		}
		return "", false
	})
	if badCfg.NetworkModeErr == nil {
		t.Fatal("expected NetworkModeErr for invalid CODEBOX_NETWORK_MODE")
	}
	if err := NewMicrosandboxRuntime(badCfg).validateConfig(); err == nil {
		t.Fatal("validateConfig must surface NetworkModeErr")
	}

	applied := &InstanceState{
		SchemaVersion:       instanceStateSchemaVersion,
		Instance:            "p",
		Isolation:           string(IsolationFull),
		Image:               msbImage,
		NetworkMode:         string(NetworkModeStrict),
		NetworkPolicyDigest: msbNetworkPolicyDigest(NetworkModeStrict, []msbAllowedDestination{{Host: msbAllowHost, Port: "443"}}),
	}
	desiredOpen := DesiredState{
		Instance:            "p",
		Isolation:           IsolationFull,
		Image:               msbImage,
		Harness:             DefaultHarness,
		NetworkMode:         NetworkModeOpen,
		NetworkPolicyDigest: msbNetworkPolicyDigest(NetworkModeOpen, nil),
	}
	reasons := creationFixedReasons(applied, desiredOpen)
	if len(reasons) != 1 || !strings.Contains(reasons[0], "strict -> open") {
		t.Fatalf("creationFixedReasons(strict->open) = %v, want mode-change reason", reasons)
	}

	desiredNewHost := DesiredState{
		Instance:    "p",
		Isolation:   IsolationFull,
		Image:       msbImage,
		Harness:     DefaultHarness,
		NetworkMode: NetworkModeStrict,
		NetworkPolicyDigest: msbNetworkPolicyDigest(NetworkModeStrict, []msbAllowedDestination{
			{Host: msbAllowHost, Port: "443"},
			{Host: "api.github.com", Port: "443"},
		}),
	}
	hostReasons := creationFixedReasons(applied, desiredNewHost)
	if len(hostReasons) != 1 || !strings.Contains(hostReasons[0], "destinations réseau autorisées") {
		t.Fatalf("creationFixedReasons(new allowed host) = %v, want destination-list reason", hostReasons)
	}

	// Unresolved credentials on an unchanged mode must carry over the applied
	// NetworkPolicyDigest instead of falsely triggering recreation.
	rt := NewMicrosandboxRuntime(Config{Isolation: IsolationFull, NetworkMode: NetworkModeStrict})
	appliedWithGitHub := &InstanceState{
		SchemaVersion:       instanceStateSchemaVersion,
		Instance:            rt.InstanceName(),
		Isolation:           string(IsolationFull),
		Image:               msbImage,
		NetworkMode:         string(NetworkModeStrict),
		NetworkPolicyDigest: desiredNewHost.NetworkPolicyDigest,
	}
	carried := rt.desiredState(false, nil, appliedWithGitHub)
	if carried.NetworkPolicyDigest != appliedWithGitHub.NetworkPolicyDigest {
		t.Fatalf("unresolved desiredState dropped NetworkPolicyDigest: got %q, want %q", carried.NetworkPolicyDigest, appliedWithGitHub.NetworkPolicyDigest)
	}
}
