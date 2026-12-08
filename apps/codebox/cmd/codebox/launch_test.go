package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

type launchReconciler struct {
	codebox.Backend
	reconcile func() error
	endpoint  string
}

func (b launchReconciler) Reconcile(context.Context) error          { return b.reconcile() }
func (b launchReconciler) Endpoint(context.Context) (string, error) { return b.endpoint, nil }

type lifecycleLaunchBackend struct {
	codebox.Backend
	endpoint   string
	operations int
}

func (b *lifecycleLaunchBackend) IsRunning(context.Context) (bool, error)  { return false, nil }
func (b *lifecycleLaunchBackend) Endpoint(context.Context) (string, error) { return b.endpoint, nil }
func (b *lifecycleLaunchBackend) Restart(context.Context) error            { b.operations++; return nil }
func (b *lifecycleLaunchBackend) Recreate(context.Context) error           { b.operations++; return nil }

func TestLifecycleLaunchWaitsForBackendReadiness(t *testing.T) {
	oldConfirm, oldTTY := confirmLaunchRecreateFn, recreateIsTTYFn
	confirmLaunchRecreateFn = func(launchRecreateScreen) (bool, error) { return true, nil }
	recreateIsTTYFn = func() bool { return true }
	t.Cleanup(func() { confirmLaunchRecreateFn, recreateIsTTYFn = oldConfirm, oldTTY })
	for _, action := range []string{"restart", "recreate"} {
		for _, healthy := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", action, healthy), func(t *testing.T) {
				var probes atomic.Int64
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					probes.Add(1)
					if !healthy {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					fmt.Fprint(w, `{"version":"2.2.5","pid":1,"urls":[],"paths":{"tmp":"/tmp/opencode"}}`)
				}))
				defer srv.Close()
				b := &lifecycleLaunchBackend{endpoint: srv.URL}
				d := codebox.NewDispatcherWith(codebox.Config{Isolation: codebox.IsolationBackend, StartTimeout: time.Nanosecond}, map[codebox.Runtime]codebox.Backend{
					codebox.RuntimeMicrosandbox: b, codebox.RuntimeAgentVM: b,
				})
				d.Launch = &codebox.LaunchUX{Terminal: true}
				var err error
				output := captureStderr(t, func() {
					if action == "recreate" {
						_, err = recreateCmd(d, codebox.Config{}, codebox.RuntimeMicrosandbox, "", "")
					} else {
						_, err = lifecycleCmd(d, codebox.RuntimeMicrosandbox, action, false)
					}
				})
				if b.operations != 1 {
					t.Fatalf("runtime operation count = %d", b.operations)
				}
				if probes.Load() == 0 {
					t.Fatal("readiness was never checked")
				}
				if (err == nil) != healthy {
					t.Fatalf("readiness error: %v", err)
				}
				if strings.Contains(output, "Agent prêt") != healthy {
					t.Fatalf("incorrect readiness checklist: %q", output)
				}
			})
		}
	}
}

func TestLaunchTimingWaitsForBackendReadiness(t *testing.T) {
	for _, healthy := range []bool{true, false} {
		t.Run(fmt.Sprint(healthy), func(t *testing.T) {
			var elapsed atomic.Int64
			oldNow := launchNowFn
			launchNowFn = func() time.Time { return time.Unix(100+elapsed.Load(), 0) }
			t.Cleanup(func() { launchNowFn = oldNow })
			var probes atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				probes.Add(1)
				elapsed.Add(140)
				if !healthy {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				fmt.Fprint(w, `{"version":"2.2.5","pid":1,"urls":[],"paths":{"tmp":"/tmp/opencode"}}`)
			}))
			defer srv.Close()
			store := codebox.NewLaunchTimingStore(codebox.DefaultFS, t.TempDir())
			u := &codebox.LaunchUX{TimingStore: store, TimingKey: "backend"}
			d := codebox.NewDispatcherWith(codebox.Config{Isolation: codebox.IsolationBackend, StartTimeout: time.Nanosecond}, nil)
			d.Launch = u
			b := launchReconciler{endpoint: srv.URL, reconcile: func() error {
				elapsed.Add(3)
				u.RecordFirstStart()
				return nil
			}}
			err := startWithLaunchReport(context.Background(), d, b)
			if probes.Load() == 0 {
				t.Fatal("readiness was never checked")
			}
			if (err == nil) != healthy {
				t.Fatalf("readiness error: %v", err)
			}
			low, high, ok := store.Observation("backend", codebox.LaunchCold)
			if healthy && (!ok || low != 143 || high != 143) {
				t.Fatalf("incomplete timing: %d..%d present=%v", low, high, ok)
			}
			if !healthy && ok {
				t.Fatal("failed readiness persisted a successful timing")
			}
		})
	}
}

func TestLaunchMeasuresCompleteReconciliationAndOnlySuccess(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			now := time.Unix(100, 0)
			oldNow := launchNowFn
			launchNowFn = func() time.Time { return now }
			t.Cleanup(func() { launchNowFn = oldNow })
			store := codebox.NewLaunchTimingStore(codebox.DefaultFS, t.TempDir())
			u := &codebox.LaunchUX{TimingStore: store, TimingKey: "measured"}
			d := codebox.NewDispatcherWith(codebox.Config{Isolation: codebox.IsolationFull}, nil)
			d.Launch = u
			b := launchReconciler{reconcile: func() error {
				now = now.Add(143 * time.Second)
				u.RecordFirstStart()
				if fail {
					return fmt.Errorf("start failed")
				}
				return nil
			}}
			err := startWithLaunchReport(context.Background(), d, b)
			if (err != nil) != fail {
				t.Fatal(err)
			}
			low, high, ok := store.Observation("measured", codebox.LaunchCold)
			if fail && ok {
				t.Fatal("failed launch was persisted")
			}
			if !fail && (!ok || low != 143 || high != 143) {
				t.Fatalf("measured %d..%d, present=%v", low, high, ok)
			}
		})
	}
}

func TestLaunchTrustDecisions(t *testing.T) {
	for _, decision := range []string{"approve", "detail", "quit", "error", "non-tty", "changed"} {
		t.Run(decision, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			config := filepath.Join(root, "opencode.json")
			if err := os.WriteFile(config, []byte(`{"mcp":{"docs":{"command":"npx"}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			oldTTY, oldChoice := launchTrustTTYFn, launchTrustChoiceFn
			t.Cleanup(func() { launchTrustTTYFn, launchTrustChoiceFn = oldTTY, oldChoice })
			launchTrustTTYFn = func() bool { return decision != "non-tty" }
			calls := 0
			launchTrustChoiceFn = func(detail string) (string, error) {
				calls++
				if decision == "non-tty" {
					t.Fatal("prompted without a terminal")
				}
				if decision == "error" {
					return "", fmt.Errorf("cancelled")
				}
				if decision == "detail" && calls == 1 {
					return "detail", nil
				}
				if decision == "detail" && !strings.Contains(detail, "opencode.json") {
					t.Fatal(detail)
				}
				if decision == "changed" {
					if err := os.WriteFile(config, []byte(`{"mcp":{"docs":{"command":"other"}}}`), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if decision == "quit" {
					return "quit", nil
				}
				return "approve", nil
			}
			err := requireTrustedExecutionInputs(root)
			approved := decision == "approve" || decision == "detail"
			if (err == nil) != approved {
				t.Fatalf("result = %v", err)
			}
			remaining, err := codebox.DiscoverUnapprovedInputs(codebox.DefaultFS, codebox.DefaultStateDir(), root)
			if err != nil {
				t.Fatal(err)
			}
			if (len(remaining) == 0) != approved {
				t.Fatalf("remaining = %v", remaining)
			}
		})
	}
}

func TestHandleInteractiveRecreateOnLaunchDeclinePreservesSandbox(t *testing.T) {
	oldConfirm := confirmLaunchRecreateFn
	oldRecover := launchRecreateRecoverFn
	oldRun := launchRecreateRunFn
	t.Cleanup(func() {
		confirmLaunchRecreateFn = oldConfirm
		launchRecreateRecoverFn = oldRecover
		launchRecreateRunFn = oldRun
	})

	recoverCalled := false
	launchRecreateRecoverFn = func(context.Context, *codebox.MicrosandboxRuntime, codebox.Config, string) int {
		recoverCalled = true
		return 0
	}
	recreateCalled := false
	launchRecreateRunFn = func(context.Context, codebox.Backend) error {
		recreateCalled = true
		return nil
	}
	var seenScreen launchRecreateScreen
	confirmLaunchRecreateFn = func(s launchRecreateScreen) (bool, error) {
		seenScreen = s
		return false, nil
	}

	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv("LOCALAPPDATA", stateDir)
	ws := t.TempDir()
	m := codebox.NewMicrosandboxRuntimeForInstance(codebox.Config{WorkspaceDir: ws}, "cb-test-recreate")
	d := codebox.NewDispatcherWith(codebox.Config{}, map[codebox.Runtime]codebox.Backend{
		codebox.RuntimeMicrosandbox: m,
	})
	recreateErr := &codebox.ErrRecreateNeeded{
		Instance: "cb-test-recreate",
		Reason:   "le serveur de modèles local a été activé sur le port 11434 (élément fixé à la création)",
		Reasons:  []string{"le serveur de modèles local a été activé sur le port 11434"},
	}

	var code int
	var err error
	errOut := captureStderr(t, func() {
		code, err = handleInteractiveRecreateOnLaunch(context.Background(), d, m, codebox.Config{WorkspaceDir: ws}, "cb-test-recreate", ws, recreateErr)
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "rien n'a été détruit") {
		t.Fatalf("declined recreate = code %d, err %v; want refusal preserving sandbox", code, err)
	}
	if !recoverCalled {
		t.Fatal("expected pre-recreate recovery inspection to run before confirmation")
	}
	if recreateCalled {
		t.Fatal("declining confirmation must never invoke Recreate")
	}
	if got := strings.Count(seenScreen.render(), recreateErr.Reason); got != 1 {
		t.Fatalf("the confirm screen must show the exact recreate cause once, got %d in:\n%s", got, seenScreen.render())
	}
	if seenScreen.Note != "" {
		t.Fatalf("a decline screen with no unrecovered changes must not carry a recovery note: %q", seenScreen.Note)
	}
	if strings.Contains(errOut, recreateErr.Reason) {
		t.Fatalf("stderr must not repeat the recreate cause before the confirm screen:\n%s", errOut)
	}
}

func TestLaunchRecreateScreenShowsCauseOnce(t *testing.T) {
	reason := "le nombre de CPU a changé (2 -> 4)"
	rendered := newLaunchRecreateScreen(reason, 2).render()
	if got := strings.Count(rendered, reason); got != 1 {
		t.Fatalf("the cause must appear exactly once in the recreate screen, got %d in:\n%s", got, rendered)
	}
	titleIdx := strings.Index(rendered, "Recréer la sandbox maintenant ?")
	descIdx := strings.Index(rendered, "Changement : "+reason)
	promptIdx := strings.Index(rendered, "Oui / Non")
	noteIdx := strings.Index(rendered, "Attention : 2")
	for name, idx := range map[string]int{"title": titleIdx, "description": descIdx, "Oui / Non": promptIdx, "note": noteIdx} {
		if idx < 0 {
			t.Fatalf("missing %s in rendered screen:\n%s", name, rendered)
		}
	}
	if !(titleIdx < descIdx && descIdx < promptIdx && promptIdx < noteIdx) {
		t.Fatalf("render order must be title, description, Oui / Non, note; got title=%d desc=%d prompt=%d note=%d", titleIdx, descIdx, promptIdx, noteIdx)
	}
}

func TestLaunchRecreateScreenNoNoteWithoutUnappliedChanges(t *testing.T) {
	reason := "une raison"
	noChanges := newLaunchRecreateScreen(reason, 0)
	if noChanges.Note != "" {
		t.Fatalf("a screen without unapplied changes must not carry a note, got %q", noChanges.Note)
	}
	if strings.Contains(noChanges.render(), "codebox workspace apply") {
		t.Fatalf("a screen without unapplied changes must not mention workspace apply:\n%s", noChanges.render())
	}
	withChanges := newLaunchRecreateScreen(reason, 3)
	if !strings.Contains(withChanges.Note, "3") || !strings.Contains(withChanges.Note, "codebox workspace apply") {
		t.Fatalf("a screen with 3 unapplied changes must name them and workspace apply, got %q", withChanges.Note)
	}
	missing := newLaunchRecreateScreen(reason, -1)
	if !strings.Contains(missing.Note, "Impossible de vérifier les modifications de la sandbox") || !strings.Contains(missing.Note, "codebox workspace apply") {
		t.Fatalf("a screen whose unapplied count could not be checked must warn and advise workspace apply, got %q", missing.Note)
	}
}

func TestHandleInteractiveRecreateOnLaunchRevalidatesExecutionTrustAfterRecovery(t *testing.T) {
	oldConfirm := confirmLaunchRecreateFn
	oldRecover := launchRecreateRecoverFn
	oldRun := launchRecreateRunFn
	oldTrustTTY := launchTrustTTYFn
	t.Cleanup(func() {
		confirmLaunchRecreateFn = oldConfirm
		launchRecreateRecoverFn = oldRecover
		launchRecreateRunFn = oldRun
		launchTrustTTYFn = oldTrustTTY
	})

	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv("LOCALAPPDATA", stateDir)
	ws := t.TempDir()
	launchTrustTTYFn = func() bool { return false }

	wantRelPath := filepath.Join(".opencode", "plugin", "recovered.ts")
	// Simulate workspace recovery applying a new guest-authored OpenCode plugin
	// into the host checkout after the initial launch trust check passed.
	launchRecreateRecoverFn = func(_ context.Context, _ *codebox.MicrosandboxRuntime, cfg codebox.Config, _ string) int {
		pluginPath := filepath.Join(cfg.WorkspaceDir, wantRelPath)
		if err := os.MkdirAll(filepath.Dir(pluginPath), 0o755); err != nil {
			t.Fatalf("mkdir plugin dir: %v", err)
		}
		if err := os.WriteFile(pluginPath, []byte("export default {}\n"), 0o644); err != nil {
			t.Fatalf("write plugin: %v", err)
		}
		return 0
	}
	confirmCalled := false
	confirmLaunchRecreateFn = func(launchRecreateScreen) (bool, error) {
		confirmCalled = true
		return true, nil
	}
	recreateCalled := false
	launchRecreateRunFn = func(context.Context, codebox.Backend) error {
		recreateCalled = true
		return nil
	}

	m := codebox.NewMicrosandboxRuntimeForInstance(codebox.Config{WorkspaceDir: ws}, "cb-test-trust")
	d := codebox.NewDispatcherWith(codebox.Config{}, map[codebox.Runtime]codebox.Backend{
		codebox.RuntimeMicrosandbox: m,
	})
	recreateErr := &codebox.ErrRecreateNeeded{
		Instance: "cb-test-trust",
		Reason:   "la mémoire de la sandbox a changé",
		Reasons:  []string{"la mémoire de la sandbox a changé"},
	}

	var code int
	var err error
	captureStderr(t, func() {
		code, err = handleInteractiveRecreateOnLaunch(context.Background(), d, m, codebox.Config{WorkspaceDir: ws}, "cb-test-trust", ws, recreateErr)
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), wantRelPath) || !strings.Contains(err.Error(), "codebox trust approve") {
		t.Fatalf("unapproved recovered plugin = code %d, err %v; want execution-trust block mentioning %q", code, err, wantRelPath)
	}
	if confirmCalled {
		t.Fatal("recreate confirmation must not run while recovered execution inputs are unapproved")
	}
	if recreateCalled {
		t.Fatal("Recreate must never run while recovered execution inputs are unapproved")
	}
}

func TestLaunchRecreateBackupPathIsUniqueAcrossRuns(t *testing.T) {
	oldNow := launchNowFn
	t.Cleanup(func() { launchNowFn = oldNow })
	stateDir := t.TempDir()

	launchNowFn = func() time.Time { return time.Date(2026, 11, 25, 10, 0, 0, 1, time.UTC) }
	first := launchRecreateBackupPath(stateDir, "cb-inst")
	launchNowFn = func() time.Time { return time.Date(2026, 11, 25, 10, 5, 0, 2, time.UTC) }
	second := launchRecreateBackupPath(stateDir, "cb-inst")

	if first == second {
		t.Fatalf("repeated automatic backups must not overwrite the same path: %q", first)
	}
	if !strings.HasPrefix(first, codebox.InstanceStateDir(stateDir, "cb-inst")) || !strings.HasSuffix(first, ".patch") {
		t.Fatalf("unexpected backup path: %q", first)
	}
}

type fakeRecreateConflictBackend struct {
	id      codebox.Runtime
	own     string
	running []string
	ports   map[string][]codebox.PortMapping
}

func (f *fakeRecreateConflictBackend) ID() codebox.Runtime                      { return f.id }
func (f *fakeRecreateConflictBackend) Start(context.Context) error              { return nil }
func (f *fakeRecreateConflictBackend) Stop(context.Context) error               { return nil }
func (f *fakeRecreateConflictBackend) Restart(context.Context) error            { return nil }
func (f *fakeRecreateConflictBackend) Recreate(context.Context) error           { return nil }
func (f *fakeRecreateConflictBackend) Clean(context.Context) error              { return nil }
func (f *fakeRecreateConflictBackend) Doctor(context.Context) error             { return nil }
func (f *fakeRecreateConflictBackend) Logs(context.Context, bool) error         { return nil }
func (f *fakeRecreateConflictBackend) Shell() error                             { return nil }
func (f *fakeRecreateConflictBackend) IsRunning(context.Context) (bool, error)  { return false, nil }
func (f *fakeRecreateConflictBackend) Endpoint(context.Context) (string, error) { return "", nil }
func (f *fakeRecreateConflictBackend) RunAgent(context.Context) error           { return nil }
func (f *fakeRecreateConflictBackend) Status(context.Context) (string, error)   { return "", nil }
func (f *fakeRecreateConflictBackend) InstanceName() string                     { return f.own }
func (f *fakeRecreateConflictBackend) RunningInstances(context.Context) ([]string, error) {
	return f.running, nil
}
func (f *fakeRecreateConflictBackend) StopInstance(context.Context, string) error { return nil }
func (f *fakeRecreateConflictBackend) InstancePortMappings(_ context.Context, name string) ([]codebox.PortMapping, error) {
	return f.ports[name], nil
}

func TestHandleInteractiveRecreateOnLaunchChecksDesiredPortsBeforeDestroy(t *testing.T) {
	oldConfirm := confirmLaunchRecreateFn
	oldRecover := launchRecreateRecoverFn
	oldRun := launchRecreateRunFn
	oldStdin := os.Stdin
	t.Cleanup(func() {
		confirmLaunchRecreateFn = oldConfirm
		launchRecreateRecoverFn = oldRecover
		launchRecreateRunFn = oldRun
		os.Stdin = oldStdin
	})

	// Non-TTY stdin so PrepareForRecreate returns the conflict error deterministically.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	os.Stdin = r
	t.Cleanup(func() { _ = r.Close() })

	launchRecreateRecoverFn = func(context.Context, *codebox.MicrosandboxRuntime, codebox.Config, string) int { return 0 }
	confirmLaunchRecreateFn = func(launchRecreateScreen) (bool, error) { return true, nil }
	recreateCalled := false
	launchRecreateRunFn = func(context.Context, codebox.Backend) error {
		recreateCalled = true
		return nil
	}

	ws := t.TempDir()
	cfg := codebox.Config{
		WorkspaceDir:    ws,
		Isolation:       codebox.IsolationFull,
		PortsConfigured: true,
		Ports:           []codebox.PortMapping{{Host: 8080, Guest: 8080}}, // new desired port
	}
	m := codebox.NewMicrosandboxRuntimeForInstance(cfg, "cb-proj-a")
	d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{
		codebox.RuntimeMicrosandbox: &fakeRecreateConflictBackend{
			id:      codebox.RuntimeMicrosandbox,
			own:     "cb-proj-a",
			running: []string{"cb-proj-b"},
			ports: map[string][]codebox.PortMapping{
				"cb-proj-a": {{Host: 8081, Guest: 8081}}, // old persisted port
				"cb-proj-b": {{Host: 8080, Guest: 8080}}, // collides with A's desired port
			},
		},
		codebox.RuntimeAgentVM: &fakeRecreateConflictBackend{id: codebox.RuntimeAgentVM, own: "opencode-cb-proj-a"},
	})
	recreateErr := &codebox.ErrRecreateNeeded{
		Instance: "cb-proj-a",
		Reason:   "les ports publiés Microsandbox ont changé",
		Reasons:  []string{"les ports publiés Microsandbox ont changé"},
	}

	var code int
	captureStderr(t, func() {
		code, err = handleInteractiveRecreateOnLaunch(context.Background(), d, m, cfg, "cb-proj-a", ws, recreateErr)
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "cb-proj-b") || !strings.Contains(err.Error(), "8080") {
		t.Fatalf("interactive launch recreate = code %d, err %v; want port 8080 conflict with cb-proj-b", code, err)
	}
	if recreateCalled {
		t.Fatal("Recreate must not destroy the existing sandbox when desired ports conflict with another running project")
	}
}

func TestAttachCmdFailsFastOnRevokedAlbertKey(t *testing.T) {
	oldCheck := launchAlbertKeyCheckFn
	t.Cleanup(func() { launchAlbertKeyCheckFn = oldCheck })

	var checkedModel string
	launchAlbertKeyCheckFn = func(_ context.Context, _ codebox.Config, activeModel string) error {
		checkedModel = activeModel
		return errors.New("la clé Albert API enregistrée a été refusée ou révoquée (HTTP 401)")
	}
	started := false
	agentRan := false
	b := &fakeRecreateConflictBackend{id: codebox.RuntimeMicrosandbox, own: "cb-proj-a"}
	d := codebox.NewDispatcherWith(codebox.Config{Isolation: codebox.IsolationFull}, map[codebox.Runtime]codebox.Backend{
		codebox.RuntimeMicrosandbox: &startTrackingBackend{fakeRecreateConflictBackend: b, started: &started, agentRan: &agentRan},
		codebox.RuntimeAgentVM:      &fakeRecreateConflictBackend{id: codebox.RuntimeAgentVM, own: "opencode-cb-proj-a"},
	})
	code, err := attachCmd(d, codebox.Config{Isolation: codebox.IsolationFull}, codebox.RuntimeMicrosandbox, "cb-proj-a", t.TempDir(), codebox.ManagedOverlay{Model: "albert/deepseek-v4-flash"})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "refusée ou révoquée") {
		t.Fatalf("attachCmd with revoked key = code %d, err %v; want immediate rejection", code, err)
	}
	if checkedModel != "albert/deepseek-v4-flash" {
		t.Fatalf("checkedModel = %q, want albert/deepseek-v4-flash", checkedModel)
	}
	if !started {
		t.Fatal("start/reconcile must still run before rejecting the key so pending secret revocations are applied")
	}
	if agentRan {
		t.Fatal("revoked Albert key must prevent launching the agent TUI")
	}
}

func TestAttachCmdPassesEffectiveOverlayModelToAlbertKeyCheck(t *testing.T) {
	oldCheck := launchAlbertKeyCheckFn
	t.Cleanup(func() { launchAlbertKeyCheckFn = oldCheck })

	var checkedModel string
	launchAlbertKeyCheckFn = func(ctx context.Context, cfg codebox.Config, activeModel string) error {
		checkedModel = activeModel
		return codebox.CheckLaunchAlbertKey(ctx, cfg, activeModel)
	}
	started := false
	agentRan := false
	albertProbed := false
	albertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		albertProbed = true
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer albertSrv.Close()
	b := &fakeRecreateConflictBackend{id: codebox.RuntimeMicrosandbox, own: "cb-proj-a"}
	// Albert and Mistral are both connected, no explicit model is chosen, and
	// only Mistral models are enabled in the overlay. EffectiveOverlay selects
	// Mistral so a revoked Albert key must not be probed or block launch.
	cfg := codebox.Config{
		Isolation: codebox.IsolationFull,
		APIKey:    "revoked-albert-key",
		Providers: []codebox.InferenceProvider{
			{Kind: codebox.ProviderAlbert, Name: "Albert API (État)", BaseURL: albertSrv.URL, CatalogueURL: albertSrv.URL + "/models", CredentialKind: codebox.CredentialAlbert, APIKeyEnv: "ALBERT_API_KEY"},
			{Kind: codebox.ProviderMistral, Name: "Mistral AI", BaseURL: "https://api.mistral.ai/v1"},
		},
	}
	overlay := codebox.ManagedOverlay{
		Model:         "",
		AlbertEnabled: false,
		Providers: []codebox.ProviderOverlay{{
			Kind:      string(codebox.ProviderMistral),
			Name:      "Mistral AI",
			BaseURL:   "https://api.mistral.ai/v1",
			APIKeyEnv: codebox.MistralAPIKeyEnv,
			Models:    []codebox.ProviderModelConfig{{ID: "mistral-large-latest", Name: "Mistral Large"}},
		}},
	}
	d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{
		codebox.RuntimeMicrosandbox: &startTrackingBackend{fakeRecreateConflictBackend: b, started: &started, agentRan: &agentRan},
		codebox.RuntimeAgentVM:      &fakeRecreateConflictBackend{id: codebox.RuntimeAgentVM, own: "opencode-cb-proj-a"},
	})
	code, err := attachCmd(d, cfg, codebox.RuntimeMicrosandbox, "cb-proj-a", t.TempDir(), overlay)
	if code != 0 || err != nil {
		t.Fatalf("attachCmd with Mistral effective fallback = code %d, err %v; want success", code, err)
	}
	if albertProbed {
		t.Fatal("Albert endpoint must not be probed when EffectiveOverlay resolves to Mistral")
	}
	if checkedModel != "mistral/mistral-large-latest" {
		t.Fatalf("checkedModel = %q, want mistral/mistral-large-latest", checkedModel)
	}
	if !started || !agentRan {
		t.Fatalf("expected start and agent launch to proceed: started=%v agentRan=%v", started, agentRan)
	}
}

type startTrackingBackend struct {
	*fakeRecreateConflictBackend
	started  *bool
	agentRan *bool
}

func (s *startTrackingBackend) Start(context.Context) error {
	*s.started = true
	return nil
}

func (s *startTrackingBackend) RunAgent(context.Context) error {
	*s.agentRan = true
	return nil
}

func TestHandleInteractiveRecreateOnLaunchPrintsReadyLinesOnce(t *testing.T) {
	oldConfirm := confirmLaunchRecreateFn
	oldRecover := launchRecreateRecoverFn
	oldRun := launchRecreateRunFn
	oldReady := launchRecreateReadyFn
	t.Cleanup(func() {
		confirmLaunchRecreateFn = oldConfirm
		launchRecreateRecoverFn = oldRecover
		launchRecreateRunFn = oldRun
		launchRecreateReadyFn = oldReady
	})
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())

	launchRecreateRecoverFn = func(context.Context, *codebox.MicrosandboxRuntime, codebox.Config, string) int { return 0 }
	confirmLaunchRecreateFn = func(launchRecreateScreen) (bool, error) { return true, nil }
	launchRecreateRunFn = func(context.Context, codebox.Backend) error { return nil }
	launchRecreateReadyFn = func(context.Context, *codebox.Dispatcher, codebox.Backend) error { return nil }

	ws := t.TempDir()
	cfg := codebox.Config{WorkspaceDir: ws, Isolation: codebox.IsolationFull}
	m := codebox.NewMicrosandboxRuntimeForInstance(cfg, "cb-proj-a")
	d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{
		codebox.RuntimeMicrosandbox: &fakeRecreateConflictBackend{id: codebox.RuntimeMicrosandbox, own: "cb-proj-a"},
		codebox.RuntimeAgentVM:      &fakeRecreateConflictBackend{id: codebox.RuntimeAgentVM, own: "opencode-cb-proj-a"},
	})
	d.Launch = &codebox.LaunchUX{Terminal: true}
	recreateErr := &codebox.ErrRecreateNeeded{
		Instance: "cb-proj-a",
		Reason:   "les ports publiés Microsandbox ont changé",
		Reasons:  []string{"les ports publiés Microsandbox ont changé"},
	}

	var code int
	var err error
	output := captureStderr(t, func() {
		code, err = handleInteractiveRecreateOnLaunch(context.Background(), d, m, cfg, "cb-proj-a", ws, recreateErr)
		// The agent step that follows the recreation prints the checklist.
		printLaunchReport(d.Launch)
	})
	if code != 0 || err != nil {
		t.Fatalf("interactive launch recreate = code %d, err %v; want 0, nil", code, err)
	}
	if n := strings.Count(output, "Agent prêt"); n != 1 {
		t.Fatalf("ready line printed %d times; want exactly once. Output:\n%s", n, output)
	}
}

// TestRecreateCmdGoesThroughTheLaunchConfirmScreen pins #765: the explicit
// 'codebox recreate' saves the work first and asks with the same screen as a
// launch-time recreation; "Non" destroys nothing.
func TestRecreateCmdGoesThroughTheLaunchConfirmScreen(t *testing.T) {
	oldConfirm, oldRecover, oldRun, oldReady, oldTTY := confirmLaunchRecreateFn, launchRecreateRecoverFn, launchRecreateRunFn, launchRecreateReadyFn, recreateIsTTYFn
	t.Cleanup(func() {
		confirmLaunchRecreateFn, launchRecreateRecoverFn, launchRecreateRunFn, launchRecreateReadyFn, recreateIsTTYFn = oldConfirm, oldRecover, oldRun, oldReady, oldTTY
	})
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv("LOCALAPPDATA", stateDir)
	ws := t.TempDir()
	cfg := codebox.Config{WorkspaceDir: ws}

	var steps []string
	launchRecreateRecoverFn = func(context.Context, *codebox.MicrosandboxRuntime, codebox.Config, string) int {
		steps = append(steps, "backup")
		return 2
	}
	launchRecreateRunFn = func(context.Context, codebox.Backend) error {
		steps = append(steps, "recreate")
		return nil
	}
	launchRecreateReadyFn = func(context.Context, *codebox.Dispatcher, codebox.Backend) error { return nil }
	var screens []launchRecreateScreen
	answer := false
	confirmLaunchRecreateFn = func(s launchRecreateScreen) (bool, error) {
		steps = append(steps, "ask")
		screens = append(screens, s)
		return answer, nil
	}

	t.Run("Non on Microsandbox", func(t *testing.T) {
		steps, screens, answer = nil, nil, false
		recreateIsTTYFn = func() bool { return true }
		m := codebox.NewMicrosandboxRuntimeForInstance(cfg, "cb-recreate-cmd")
		d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{codebox.RuntimeMicrosandbox: m})
		var code int
		var err error
		out := captureStdout(t, func() {
			code, err = recreateCmd(d, cfg, codebox.RuntimeMicrosandbox, "cb-recreate-cmd", ws)
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "rien n'a été détruit") {
			t.Fatalf("declined recreate = code %d, err %v; want a refusal that destroys nothing", code, err)
		}
		if strings.Join(steps, ",") != "backup,ask" {
			t.Fatalf("steps = %v; want the automatic backup, then the question, and no recreation", steps)
		}
		s := screens[0]
		if s.Title != "Recréer la sandbox maintenant ?" || !strings.Contains(s.Description, "codebox recreate") || !strings.Contains(s.Note, "2 fichier(s)") {
			t.Fatalf("recreate must use the launch confirm screen with its cause and unapplied files, got %+v", s)
		}
		// The explicit command does not start the agent: the screen must not
		// promise it.
		if strings.Contains(s.Description, "relance l'agent") || s.Prompt != "Recréer la sandbox ?" {
			t.Fatalf("recreate screen must not announce an agent start, got %+v", s)
		}
		if strings.Contains(out, "Lancez 'codebox'") {
			t.Fatalf("a declined recreate must not print the next step:\n%s", out)
		}
	})

	t.Run("Oui on another runtime", func(t *testing.T) {
		steps, screens, answer = nil, nil, true
		recreateIsTTYFn = func() bool { return true }
		b := &fakeRecreateConflictBackend{id: codebox.RuntimeAgentVM, own: "opencode-cb"}
		d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{
			codebox.RuntimeAgentVM:      b,
			codebox.RuntimeMicrosandbox: &fakeRecreateConflictBackend{id: codebox.RuntimeMicrosandbox, own: "cb"},
		})
		var code int
		var err error
		out := captureStdout(t, func() {
			code, err = recreateCmd(d, cfg, codebox.RuntimeAgentVM, "opencode-cb", ws)
		})
		if code != 0 || err != nil {
			t.Fatalf("confirmed recreate = code %d, err %v", code, err)
		}
		// No Microsandbox guest to back up: the question still comes first.
		if strings.Join(steps, ",") != "ask,recreate" {
			t.Fatalf("steps = %v; want the question before the recreation", steps)
		}
		if !strings.Contains(out, "Lancez 'codebox' pour démarrer l'agent.") {
			t.Fatalf("missing next step after recreate:\n%s", out)
		}
	})

	t.Run("no project folder skips the backup", func(t *testing.T) {
		steps, screens, answer = nil, nil, false
		recreateIsTTYFn = func() bool { return true }
		m := codebox.NewMicrosandboxRuntimeForInstance(cfg, "cb-recreate-cmd")
		d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{codebox.RuntimeMicrosandbox: m})
		if _, err := recreateCmd(d, cfg, codebox.RuntimeMicrosandbox, "cb-recreate-cmd", ""); err == nil {
			t.Fatal("declined recreate must return a refusal")
		}
		if strings.Join(steps, ",") != "ask" {
			t.Fatalf("steps = %v; without a project folder recreate must ask without backing up", steps)
		}
	})

	t.Run("no terminal refuses", func(t *testing.T) {
		steps, screens, answer = nil, nil, true
		recreateIsTTYFn = func() bool { return false }
		m := codebox.NewMicrosandboxRuntimeForInstance(cfg, "cb-recreate-cmd")
		d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{codebox.RuntimeMicrosandbox: m})
		code, err := recreateCmd(d, cfg, codebox.RuntimeMicrosandbox, "cb-recreate-cmd", ws)
		if code != 1 || err == nil || !strings.Contains(err.Error(), "exige une confirmation interactive") {
			t.Fatalf("non-interactive recreate = code %d, err %v; want a refusal", code, err)
		}
		if len(steps) != 0 {
			t.Fatalf("non-interactive recreate must neither back up, ask nor recreate: %v", steps)
		}
	})
}

type logTailBackend struct {
	*startTrackingBackend
	log string
}

// LogTail mirrors MicrosandboxRuntime.LogTail on a fixed log.
func (l *logTailBackend) LogTail(_ context.Context, n int) (string, error) {
	lines := strings.Split(strings.TrimRight(l.log, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}

// TestAttachCmdShowsLogTailWhenAgentExitsAtOnce is the #764 regression: an
// agent that exits right after its start printed only "Session terminée".
func TestAttachCmdShowsLogTailWhenAgentExitsAtOnce(t *testing.T) {
	oldCheck, oldNow := launchAlbertKeyCheckFn, launchNowFn
	t.Cleanup(func() { launchAlbertKeyCheckFn, launchNowFn = oldCheck, oldNow })
	launchAlbertKeyCheckFn = func(context.Context, codebox.Config, string) error { return nil }

	var log strings.Builder
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&log, "ligne %02d\n", i)
	}
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		early   bool
	}{
		{"immediate exit", time.Second, true},
		{"normal session", 10 * time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, agentRan := false, false
			// The clock moves by tc.elapsed while the agent runs.
			launchNowFn = func() time.Time {
				if agentRan {
					return time.Unix(100, 0).Add(tc.elapsed)
				}
				return time.Unix(100, 0)
			}
			b := &logTailBackend{
				startTrackingBackend: &startTrackingBackend{fakeRecreateConflictBackend: &fakeRecreateConflictBackend{id: codebox.RuntimeMicrosandbox, own: "cb-proj-a"}, started: &started, agentRan: &agentRan},
				log:                  log.String(),
			}
			cfg := codebox.Config{Isolation: codebox.IsolationFull}
			d := codebox.NewDispatcherWith(cfg, map[codebox.Runtime]codebox.Backend{
				codebox.RuntimeMicrosandbox: b,
				codebox.RuntimeAgentVM:      &fakeRecreateConflictBackend{id: codebox.RuntimeAgentVM, own: "opencode-cb-proj-a"},
			})
			var code int
			var err error
			stderr := captureStderr(t, func() {
				captureStdout(t, func() {
					code, err = attachCmd(d, cfg, codebox.RuntimeMicrosandbox, "cb-proj-a", t.TempDir(), codebox.ManagedOverlay{Model: "mistral/mistral-large-latest"})
				})
			})
			if code != 0 || err != nil || !agentRan {
				t.Fatalf("attachCmd = %d, %v (agentRan=%v)", code, err, agentRan)
			}
			if !tc.early {
				if strings.Contains(stderr, "ligne") || strings.Contains(stderr, "codebox logs") {
					t.Fatalf("a normal session must not print the log tail, got %q", stderr)
				}
				return
			}
			if !strings.Contains(stderr, "ligne 06") || !strings.Contains(stderr, "ligne 15") || strings.Contains(stderr, "ligne 05") {
				t.Fatalf("early exit must print the last 10 log lines, got %q", stderr)
			}
			if !strings.Contains(stderr, "codebox logs") {
				t.Fatalf("early exit must name 'codebox logs', got %q", stderr)
			}
		})
	}
}

// A byte already waiting on the terminal must not answer the destructive
// recreate question: a stray "y" used to accept it before the screen was
// drawn, so the sandbox was recreated with no visible question (#765).
func TestLaunchRecreateScreenIgnoresStrayYesKey(t *testing.T) {
	screen := newLaunchRecreateScreen("l'agent a changé (opencode -> pi)", 0)
	cases := []struct {
		name  string
		input string
		want  bool
	}{
		{"stray y then Entrée keeps Non", "y\r", false},
		{"Entrée alone keeps Non", "\r", false},
		{"← then Entrée chooses Oui", "\x1b[D\r", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			var got bool
			var err error
			go func() {
				defer close(done)
				got, err = screen.ask(strings.NewReader(tc.input), io.Discard)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the recreate question never returned")
			}
			if err != nil {
				t.Fatalf("ask: %v", err)
			}
			if got != tc.want {
				t.Fatalf("answer = %v, want %v", got, tc.want)
			}
		})
	}
}
