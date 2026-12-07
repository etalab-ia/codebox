package assets

import (
	"strings"
	"testing"
)

func TestReadEveryAsset(t *testing.T) {
	for _, name := range Files {
		data, err := Read(name)
		if err != nil {
			t.Fatalf("Read(%q): %v", name, err)
		}
		if len(data) == 0 {
			t.Fatalf("asset %s is empty", name)
		}
	}
}

func TestManagedGuestOpenCodeUsesPrivateNPMPrefix(t *testing.T) {
	for _, name := range []string{"guest-prep.sh", "browser-guest-prep.sh"} {
		data, err := Read(name)
		if err != nil {
			t.Fatal(err)
		}
		script := string(data)
		for _, want := range []string{
			`npm install --global --prefix /opt/codebox/opencode "@opencode/cli@${CODEBOX_OPENCODE_VERSION}"`,
			`ln -sf /opt/codebox/opencode/bin/opencode /usr/local/bin/opencode`,
			`test "$(opencode --version)" = "opencode v${CODEBOX_OPENCODE_VERSION}"`,
		} {
			// The browser script uses the same expansion without braces at this assertion.
			if strings.Contains(want, `test `) && name == "browser-guest-prep.sh" {
				want = `test "$(opencode --version)" = "opencode v$CODEBOX_OPENCODE_VERSION"`
			}
			if !strings.Contains(script, want) {
				t.Errorf("%s missing namespace-safe pinned v2 install: %s", name, want)
			}
		}
		if strings.Contains(script, "npm install --global --force") {
			t.Fatalf("%s must not force overwrite another package's bin", name)
		}
	}
}

// TestBrowserGuestPrepInstallsPython3 pins python3 on the browser guest apt
// line: agents expect it (e.g. python3 -m http.server) as in the standard image.
func TestBrowserGuestPrepInstallsPython3(t *testing.T) {
	data, err := Read("browser-guest-prep.sh")
	if err != nil {
		t.Fatal(err)
	}
	want := "ca-certificates curl git libnss3-tools python3 xz-utils"
	if !strings.Contains(string(data), want) {
		t.Fatalf("browser-guest-prep.sh apt install line missing python3: want %q", want)
	}
}

func TestReadRejectsUnknownAsset(t *testing.T) {
	if _, err := Read("unknown"); err == nil {
		t.Fatal("expected an error for an unknown asset")
	}
}

// TestGuestPrepMessagesAreFrench pins the user-facing prose of the guest
// provisioning scripts. Their output surfaces in provisioning logs, so it must
// stay French like the rest of the CLI; identifiers, commands, paths and
// environment variable names are deliberately preserved verbatim.
func TestGuestPrepMessagesAreFrench(t *testing.T) {
	want := map[string][]string{
		"agentvm-base-prep.sh": {
			`codebox : installation des paquets de base…`,
			`codebox : installation de Node.js ${NODE_MAJOR}…`,
			`codebox : installation d'OpenCode…`,
			`codebox : OpenCode n'a pas été installé dans \$HOME/.opencode/bin/opencode`,
			`codebox : opencode est introuvable dans le PATH système après l'installation`,
			`codebox : provisioning du template de base terminé.`,
		},
		"pi-guest-prep.sh": {
			`pi-guest-prep : la variable HOME n'est pas définie dans la sandbox`,
			`pi-guest-prep : la configuration Pi gérée est absente de l'environnement de la sandbox`,
			`pi-guest-prep : le hash de la configuration Pi gérée est absent de l'environnement de la sandbox`,
		},
		"browser-guest-prep.sh": {
			`Chromium n'est pas qualifié pour $(uname -m)`,
			`Node.js ${CODEBOX_NODE_VERSION} n'est pas qualifié pour $(uname -m)`,
		},
	}
	// The English wording these messages replaced must not come back.
	english := []string{
		"installing base packages",
		"installing OpenCode",
		"did not install to",
		"is not resolvable on the system PATH",
		"provisioning complete",
		"HOME is not set in the guest",
		"is missing from the guest environment",
		"is not qualified for",
	}

	for name, snippets := range want {
		data, err := Read(name)
		if err != nil {
			t.Fatalf("Read(%q): %v", name, err)
		}
		script := string(data)
		for _, snippet := range snippets {
			if !strings.Contains(script, snippet) {
				t.Errorf("%s missing French user-facing message: %s", name, snippet)
			}
		}
		for _, snippet := range english {
			if strings.Contains(script, snippet) {
				t.Errorf("%s still contains English user-facing prose: %s", name, snippet)
			}
		}
	}
}

// TestPiGuestPrepInstallsPiSearchTools pins the Alpine packages Pi needs at
// startup. Without them Pi tries to download fd and rg from GitHub releases,
// which the strict guest egress policy (#552) blocks.
func TestPiGuestPrepInstallsPiSearchTools(t *testing.T) {
	data, err := Read("pi-guest-prep.sh")
	if err != nil {
		t.Fatal(err)
	}
	var apkLine string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "apk add --no-cache") {
			apkLine = line
			break
		}
	}
	if apkLine == "" {
		t.Fatal("pi-guest-prep.sh has no `apk add --no-cache` line")
	}
	tokens := strings.Fields(apkLine)
	for _, want := range []string{"fd", "ripgrep"} {
		found := false
		for _, token := range tokens {
			if token == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("apk add line misses Alpine package %q: %s", want, apkLine)
		}
	}
}
