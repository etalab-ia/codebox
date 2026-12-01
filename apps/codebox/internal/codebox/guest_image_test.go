package codebox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidatePinnedImageRef(t *testing.T) {
	t.Parallel()

	validDigest := strings.Repeat("a", 64)
	valid := []string{
		"ghcr.io/etalab-ia/codebox-guest@sha256:" + validDigest,
		"ghcr.io/etalab-ia/codebox-guest:sha-abc123@sha256:" + validDigest,
	}
	for _, ref := range valid {
		if err := ValidatePinnedImageRef(ref); err != nil {
			t.Fatalf("ValidatePinnedImageRef(%q) unexpected error: %v", ref, err)
		}
	}

	invalid := []string{
		"ghcr.io/etalab-ia/codebox-guest:latest",
		"ghcr.io/etalab-ia/codebox-guest:v1",
		"ghcr.io/etalab-ia/codebox-guest:latest@sha256:" + validDigest,
		"ghcr.io/etalab-ia/codebox-guest@sha256:" + strings.Repeat("A", 64),
		"ghcr.io/etalab-ia/codebox-guest@sha256:short",
		"@sha256:" + validDigest,
		"ghcr.io/etalab-ia/codebox-guest @sha256:" + validDigest,
	}
	for _, ref := range invalid {
		if err := ValidatePinnedImageRef(ref); err == nil {
			t.Fatalf("ValidatePinnedImageRef(%q) accepted unpinned/invalid reference", ref)
		}
	}
}

func TestLoadConfigGuestImageOverrides(t *testing.T) {
	t.Parallel()

	digest := strings.Repeat("0", 64)
	customGuest := "ghcr.io/etalab-ia/codebox-guest@sha256:" + digest
	customBrowser := "ghcr.io/etalab-ia/codebox-guest-browser@sha256:" + digest

	cfg := LoadConfig(func(k string) (string, bool) {
		switch k {
		case "CODEBOX_GUEST_IMAGE":
			return customGuest, true
		case "CODEBOX_BROWSER_IMAGE":
			return customBrowser, true
		default:
			return "", false
		}
	})
	if cfg.GuestImageErr != nil {
		t.Fatalf("unexpected GuestImageErr: %v", cfg.GuestImageErr)
	}
	if got := msbImageForConfig(cfg, nil); got != customGuest {
		t.Fatalf("msbImageForConfig(standard) = %q, want %q", got, customGuest)
	}
	if got := msbImageForConfig(cfg, []string{"chrome-devtools"}); got != customBrowser {
		t.Fatalf("msbImageForConfig(browser) = %q, want %q", got, customBrowser)
	}

	badCfg := LoadConfig(func(k string) (string, bool) {
		if k == "CODEBOX_GUEST_IMAGE" {
			return "ghcr.io/etalab-ia/codebox-guest:latest", true
		}
		return "", false
	})
	if badCfg.GuestImageErr == nil {
		t.Fatal("expected GuestImageErr for floating tag")
	}
	rt := NewMicrosandboxRuntime(badCfg)
	if err := rt.validateConfig(); err == nil {
		t.Fatal("validateConfig must surface GuestImageErr")
	}
}

func TestGuestPrepSkipsNetworkInstallsOnPrebakedImage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}
	t.Parallel()

	// Exercise the browser-guest-prep prebaked fast-path and standard guest-prep
	// guards in an isolated fake root/PATH where apk, apt-get, curl, and npm
	// fail unconditionally if invoked.
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	stateDir := filepath.Join(tmp, "var/lib/codebox")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Failing stubs for every network package manager / downloader.
	for _, cmd := range []string{"apk", "apt-get", "curl", "npm"} {
		script := "#!/bin/sh\necho \"unexpected network command: " + cmd + " $*\" >&2\nexit 99\n"
		if err := os.WriteFile(filepath.Join(binDir, cmd), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Stub prebaked binaries returning exact pinned versions.
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho 'opencode v"+OpenCodeVersion+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "pi"), []byte("#!/bin/sh\necho '"+PiVersion+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "chrome-devtools-mcp"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Prebaked markers inside the fake state directory.
	if err := os.WriteFile(filepath.Join(stateDir, "toolchain-ready"), []byte("prebaked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "prebaked-browser-mcps"), []byte("chrome-devtools-mcp@1.10.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rewriteStatePath := func(s string) string {
		return strings.ReplaceAll(s, "/var/lib/codebox", stateDir)
	}

	homeDir := filepath.Join(tmp, "home")
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	baseEnv := []string{
		"PATH=" + binDir + ":/usr/bin:/bin",
		"HOME=" + homeDir,
		"CODEBOX_OPENCODE_VERSION=" + OpenCodeVersion,
		"CODEBOX_PI_VERSION=" + PiVersion,
		"CODEBOX_PI_MODELS_JSON={}",
		"CODEBOX_PI_SETTINGS_JSON={}",
		"CODEBOX_PI_MCP_JSON={}",
		"CODEBOX_PI_CONFIG_FINGERPRINT=fp-pi",
		"CODEBOX_BROWSER_MCP_PACKAGES=chrome-devtools-mcp@1.10.1",
		"CODEBOX_BROWSER_MCP_BINARIES=chrome-devtools-mcp",
		"CODEBOX_BROWSER_MCP_FINGERPRINT=fp-browser",
	}

	for name, script := range map[string]string{
		"guest-prep.sh":         rewriteStatePath(guestPrepScript),
		"pi-guest-prep.sh":      rewriteStatePath(piGuestPrepScript),
		"browser-guest-prep.sh": rewriteStatePath(browserGuestPrepScript),
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("/bin/sh", "-c", script)
			cmd.Env = baseEnv
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s failed on prebaked markers (should make zero network calls): %v\noutput:\n%s", name, err, out)
			}
		})
	}

	// Confirm browser-mcps-ready marker was stamped from the prebaked list.
	gotMarker, err := os.ReadFile(filepath.Join(stateDir, "browser-mcps-ready"))
	if err != nil {
		t.Fatalf("browser-mcps-ready not written: %v", err)
	}
	if strings.TrimSpace(string(gotMarker)) != "fp-browser" {
		t.Fatalf("browser-mcps-ready = %q, want %q", strings.TrimSpace(string(gotMarker)), "fp-browser")
	}
}
