package codebox

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGuestGitIdentityIsAgent(t *testing.T) {
	// A host identity saved by the old setup wizard must not shape guest
	// commits: the agent commits under its own fixed identity, never the
	// host's saved one.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	settingsPath, err := UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteUserSettings(DefaultFS, settingsPath, UserSettings{
		SchemaVersion: 1, GitName: "Host User", GitEmail: "host@example.test",
	}); err != nil {
		t.Fatal(err)
	}

	name, email := guestGitIdentity()
	if name != agentGitName || email != agentGitEmail {
		t.Fatalf("guestGitIdentity = %q <%s>", name, email)
	}

	client := &fakeMSBClient{}
	m := newTestMicrosandbox(t, client)
	env := m.sandboxEnv()
	if env[msbGitNameEnv] != agentGitName || env[msbGitEmailEnv] != agentGitEmail {
		t.Fatalf("sandboxEnv identity = %q <%s>", env[msbGitNameEnv], env[msbGitEmailEnv])
	}
	next := m.nextStartEnv()
	if next[msbGitNameEnv] != agentGitName || next[msbGitEmailEnv] != agentGitEmail {
		t.Fatalf("nextStartEnv identity = %q <%s>", next[msbGitNameEnv], next[msbGitEmailEnv])
	}

	// The initial snapshot commit in the guest uses the same identity, and
	// the host's saved one never reaches the bootstrap script.
	if err := m.ensureGuestRepository(context.Background()); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(client.calls, "\n")
	if !strings.Contains(joined, "user.name='codebox (AI agent)'") || !strings.Contains(joined, "user.email='codebox@noreply.etalab.gouv.fr'") {
		t.Fatalf("the guest bootstrap does not commit under the agent identity; calls: %v", client.calls)
	}
	if strings.Contains(joined, "Host User") {
		t.Fatalf("the host identity reached the guest bootstrap; calls: %v", client.calls)
	}
}

func TestProviderKeyAssignmentsSorted(t *testing.T) {
	got := providerKeyAssignments(map[string]string{
		"PROVIDER_B": "val-b",
		"PROVIDER_A": "val-a",
	})
	want := []string{
		"PROVIDER_A=val-a",
		"PROVIDER_B=val-b",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("providerKeyAssignments = %v, want %v", got, want)
	}
	if empty := providerKeyAssignments(nil); len(empty) != 0 {
		t.Fatalf("providerKeyAssignments(nil) = %v, want empty", empty)
	}
}
