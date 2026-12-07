package main

import (
	"bufio"
	"charm.land/huh/v2"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// stubCatalogueCheck replaces the catalogue validator for one test. The real
// one needs an Albert credential and a reachable (or cached) catalogue, so a
// test that exercises it fails on a machine that has those — which is exactly
// how this seam came to exist.
func stubCatalogueCheck(t *testing.T, fn func(root, model string) (string, error)) {
	t.Helper()
	orig := catalogueModelWarningFn
	catalogueModelWarningFn = fn
	t.Cleanup(func() { catalogueModelWarningFn = orig })
}

func stubProjectSkills(t *testing.T) {
	t.Helper()
	original := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return []codebox.ProjectSkill{{ID: "official/example", Name: "example", Description: "fixture"}}, nil
	}
	t.Cleanup(func() { projectSkillCatalogueFn = original })
}

func stubInitSkillResolver(t *testing.T) {
	t.Helper()
	originalResolve, originalVerify := resolveInitProjectSkillsFn, verifyInitProjectSkillsFn
	resolveInitProjectSkillsFn = func(_ context.Context, ids []string) ([]codebox.ProjectSkill, map[string]codebox.SkillLock, error) {
		entries := make([]codebox.ProjectSkill, 0, len(ids))
		locks := make(map[string]codebox.SkillLock, len(ids))
		for _, id := range ids {
			entries = append(entries, codebox.ProjectSkill{ID: id, Name: strings.TrimPrefix(id, "official/")})
			locks[id] = codebox.SkillLock{
				Repository: "https://github.com/etalab-ia/skills.git",
				Revision:   strings.Repeat("a", 40),
				SHA256:     strings.Repeat("b", 64),
			}
		}
		return entries, locks, nil
	}
	verifyInitProjectSkillsFn = func([]string, map[string]codebox.SkillLock) error { return nil }
	t.Cleanup(func() {
		resolveInitProjectSkillsFn, verifyInitProjectSkillsFn = originalResolve, originalVerify
	})
}

func TestPrintInitIntroShowsProjectAndSteps(t *testing.T) {
	root := filepath.Join(t.TempDir(), "qa-codebox-scratch")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if !printInitIntro(root, bufio.NewReader(strings.NewReader("\n"))) {
			t.Fatal("empty Enter line should start init")
		}
	})
	for _, want := range []string{
		"Configuration du projet : qa-codebox-scratch",
		"Dossier : " + root,
		"Microsandbox (recommandé) travaille sur une copie filtrée",
		"vos fichiers .env",
		"1. Agent",
		"2. Sandbox",
		"3. Skills (facultatif)",
		"4 étapes",
		"4. GitHub (facultatif)",
		"La configuration est enregistrée à la fin de ces étapes",
		"Appuyez sur Entrée pour commencer, ou sur Ctrl+C pour quitter.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("intro is missing %q; output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "les fichiers ignorés par git n'y sont jamais copiés") {
		t.Fatalf("intro overstates workspace filtering for mounted runtimes: %s", out)
	}
}

func TestInitInteractiveUsesDisplayedDirectoryWithoutPrompting(t *testing.T) {
	got := initOptionsWithDisplayedRoot(initOptions{Set: map[string]bool{}})
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got.Root != cwd || !got.Set["root"] {
		t.Fatalf("interactive root = %q, root supplied = %v; want %q and true", got.Root, got.Set["root"], cwd)
	}

	root := t.TempDir()
	got = initOptionsWithDisplayedRoot(initOptions{Root: root, Set: map[string]bool{}})
	if got.Root != root || !got.Set["root"] {
		t.Fatalf("explicit root = %q, root supplied = %v; want %q and true", got.Root, got.Set["root"], root)
	}
}

func TestPrintInitIntroEOFStopsBeforeInit(t *testing.T) {
	out := captureStdout(t, func() {
		if printInitIntro(t.TempDir(), bufio.NewReader(strings.NewReader(""))) {
			t.Fatal("EOF must cancel init")
		}
	})
	if !strings.Contains(out, "La configuration est enregistrée à la fin de ces étapes") {
		t.Fatalf("intro was not shown before cancellation: %q", out)
	}
}

func TestInitSetupOfferRunsSetupBeforeContinuing(t *testing.T) {
	originalCheck, originalSetup := initAlbertCredentialCheckFn, runInitSetupFn
	initAlbertCredentialCheckFn = func() error { return codebox.ErrCredentialNotFound }
	setupCalled := false
	runInitSetupFn = func(bool) (int, error) {
		setupCalled = true
		return 0, nil
	}
	t.Cleanup(func() {
		initAlbertCredentialCheckFn, runInitSetupFn = originalCheck, originalSetup
	})

	out := captureStdout(t, func() {
		proceed, code, err := ensureInitSetup(bufio.NewReader(strings.NewReader("\n")))
		if !proceed || code != 0 || err != nil {
			t.Fatalf("ensureInitSetup = %v, %d, %v", proceed, code, err)
		}
	})
	if !setupCalled {
		t.Fatal("missing global configuration must run setup before the project wizard")
	}
	if !strings.Contains(out, "Configurer ce poste d'abord ? [O/n]") || strings.Contains(out, "[Y/n]") || strings.Contains(out, "codebox setup") {
		t.Fatalf("setup offer must use French [O/n] prompt, got: %q", out)
	}
}

func TestInitSetupOfferCanBeDeclinedWithoutError(t *testing.T) {
	originalCheck, originalSetup := initAlbertCredentialCheckFn, runInitSetupFn
	initAlbertCredentialCheckFn = func() error { return codebox.ErrCredentialNotFound }
	runInitSetupFn = func(bool) (int, error) {
		t.Fatal("declining must not launch setup")
		return 1, nil
	}
	t.Cleanup(func() {
		initAlbertCredentialCheckFn, runInitSetupFn = originalCheck, originalSetup
	})

	out := captureStdout(t, func() {
		proceed, code, err := ensureInitSetup(bufio.NewReader(strings.NewReader("n\n")))
		if proceed || code != 0 || err != nil {
			t.Fatalf("declined setup = %v, %d, %v; want clean stop", proceed, code, err)
		}
	})
	if !strings.Contains(out, "Vous pourrez relancer 'codebox' dans le dossier du projet.") || strings.Contains(out, "codebox setup") {
		t.Fatalf("decline guidance missing: %q", out)
	}
}

func TestInitSetupCheckUsesDefaultAlbertCredentialNotNamedReferences(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(codebox.ProjectStateDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{CredentialRef: "missing-project-ref"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{CredentialRef: "missing-user-ref"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALBERT_API_KEY", "test-albert-key")
	t.Chdir(root)

	for _, tc := range []struct {
		name string
		ref  string
	}{
		{name: "environment named reference", ref: "missing-env-ref"},
		{name: "user settings named reference", ref: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CODEBOX_CREDENTIAL_REF", tc.ref)
			needed, err := initSetupNeeded()
			if err != nil || needed {
				t.Fatalf("setup needed = %v, err = %v; usable default Albert key should mean setup is complete", needed, err)
			}
		})
	}
}

func TestInitCmdRejectsInvalidOptionsBeforeOfferingSetup(t *testing.T) {
	originalTTY, originalStdoutTTY := initTTYFn, initStdoutTTYFn
	originalCredentialCheck := initAlbertCredentialCheckFn
	initTTYFn = func() bool { return true }
	initStdoutTTYFn = func() bool { return true }
	setupCheckCalled := false
	initAlbertCredentialCheckFn = func() error {
		setupCheckCalled = true
		return codebox.ErrCredentialNotFound
	}
	t.Cleanup(func() {
		initTTYFn, initStdoutTTYFn = originalTTY, originalStdoutTTY
		initAlbertCredentialCheckFn = originalCredentialCheck
	})

	code, err := initCmd([]string{"--runtime", "unknown"})
	if code != 2 || err == nil || !strings.Contains(err.Error(), "--microsandbox") {
		t.Fatalf("initCmd invalid runtime = %d, %v; want validation error before interaction", code, err)
	}
	if setupCheckCalled {
		t.Fatal("invalid options must be rejected before the global setup offer")
	}
}

// stubWizardHuh forces the line-based wizard path. The scripted tests drive
// initRun with tty=true and a string reader; the seam's production probe
// would be false there (stdout is a pipe), but pinning it keeps the tests
// independent of what the test binary's streams happen to be.
func stubWizardHuh(t *testing.T) {
	orig := wizardHuhFn
	wizardHuhFn = func() bool { return false }
	t.Cleanup(func() { wizardHuhFn = orig })
}

func stubCombinedFirstRunLegacy(t *testing.T) {
	t.Helper()
	original := combinedFirstRunFn
	combinedFirstRunFn = func(opts initOptions, in *bufio.Reader) (int, error) {
		return initRun(opts, in, true)
	}
	t.Cleanup(func() { combinedFirstRunFn = original })
}

func initTestProject(t *testing.T) string {
	t.Helper()
	stubWizardHuh(t)
	originalInstallHint := runtimeInstallHintFn
	runtimeInstallHintFn = func(codebox.Runtime) (bool, string) { return true, "" }
	t.Cleanup(func() { runtimeInstallHintFn = originalInstallHint })
	// The wizard resolves the GitHub origin, the stored credential and its
	// rights before offering the approval question (#155, #169). Stub both
	// seams so the scripted tests stay hermetic: the real ones read the host
	// keychain and a real git remote. Tests that exercise GitHub behavior
	// install their own stub. Both are sealed here because the flag path and
	// the interactive path each consult one of them, so leaving either real
	// makes the helper depend on what the host happens to have.
	originalProbe, originalPreflight := githubInitProbeFn, githubInitPreflightFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "owner",
			Rights:    codebox.GitHubRepoRightsOK,
		}
	}
	githubInitPreflightFn = func(string) (codebox.GitHubRemote, error) {
		return codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"}, nil
	}
	t.Cleanup(func() { githubInitProbeFn, githubInitPreflightFn = originalProbe, originalPreflight })
	originalSaveLastSkills := saveLastSkillsFn
	saveLastSkillsFn = func([]string) error { return nil }
	t.Cleanup(func() { saveLastSkillsFn = originalSaveLastSkills })
	originalReuse := reusePreviousSetupFn
	reusePreviousSetupFn = func(string, string) (bool, error) { return false, nil }
	t.Cleanup(func() { reusePreviousSetupFn = originalReuse })
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 32, MemoryMB: 262144}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func stubMCPBindingStateDir(t *testing.T) string {
	t.Helper()
	stateDir := t.TempDir()
	original := mcpBindingStateDirFn
	mcpBindingStateDirFn = func() string { return stateDir }
	t.Cleanup(func() { mcpBindingStateDirFn = original })
	return stateDir
}

// TestParseInitArgs pins the flag surface, including the two numeric options.
func TestParseInitArgs(t *testing.T) {
	opts, err := parseInitArgs([]string{
		"--root", "/tmp/p", "--runtime", "agent-vm", "--isolation", "backend", "--harness", "pi",
		"--model", "albert/x", "--cpus", "4", "--memory-mb", "2048",
		"--credential-ref", "work", "--github", "--skill", "official/rgaa",
		"--skill", "experimental/rag-parse", "--local-only-skills", "--replace", "--yes",
	})
	if err != nil {
		t.Fatalf("parseInitArgs: %v", err)
	}
	if opts.Root != "/tmp/p" || opts.Runtime != "agent-vm" || opts.Isolation != "backend" || opts.Harness != "pi" ||
		opts.Model != "albert/x" || opts.CPUs != 4 || opts.MemoryMB != 2048 ||
		opts.CredentialRef != "work" || !opts.GitHub || !opts.Replace || !opts.Yes ||
		len(opts.Skills) != 2 || !opts.SkillsLocalOnly {
		t.Fatalf("options = %+v", opts)
	}
	if _, err := parseInitArgs([]string{"--small-model", "albert/ministral-3-8b-instruct-2512"}); err == nil {
		t.Fatalf("--small-model must be rejected once dropped")
	}
	if !opts.Set["root"] || !opts.Set["cpus"] || !opts.Set["memory-mb"] || !opts.Set["github"] ||
		!opts.Set["skills"] || !opts.Set["skills-storage"] || !opts.Set["harness"] {
		t.Fatalf("every supplied field must be recorded as set: %v", opts.Set)
	}
	for _, args := range [][]string{{"--harness", "claude"}, {"--harness", "Pi"}} {
		if _, err := parseInitArgs(args); err == nil {
			t.Fatalf("%v must be rejected: the stored value is exact", args)
		}
	}
	readableMemory, err := parseInitArgs([]string{"--memory-mb", "2.5G"})
	if err != nil || readableMemory.MemoryMB != 2560 {
		t.Fatalf("--memory-mb 2.5G parsed as %d MiB, err=%v; want 2560", readableMemory.MemoryMB, err)
	}
	duplicate, err := parseInitArgs([]string{"--skill", "official/rgaa", "--skill", "official/rgaa"})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateInitOptions(duplicate); err == nil || !strings.Contains(err.Error(), "sélectionné plusieurs fois") {
		t.Fatalf("duplicate skill selection error = %v", err)
	}
	for _, args := range [][]string{{"--cpus", "many"}, {"--memory-mb", "x"}, {"--root"}, {"--bogus"}} {
		if _, err := parseInitArgs(args); err == nil {
			t.Fatalf("%v must be rejected", args)
		}
	}
}

func TestInitFlagsCannotExceedHostResourceCap(t *testing.T) {
	root := initTestProject(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	for _, tc := range []struct {
		name string
		opts initOptions
	}{
		{"CPU", initOptions{Root: root, CPUs: 9, Set: map[string]bool{"root": true, "cpus": true}}},
		{"memory", initOptions{Root: root, MemoryMB: 16385, Set: map[string]bool{"root": true, "memory-mb": true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, err := initRun(tc.opts, bufio.NewReader(strings.NewReader("")), false); code == 0 || err == nil || !strings.Contains(err.Error(), "dépasse la capacité détectée du poste") {
				t.Fatalf("initRun = %d, %v; want host capacity rejection", code, err)
			}
		})
	}
}

func TestNonInteractiveHighResourceAllocationRequiresYes(t *testing.T) {
	root := initTestProject(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	options := initOptions{
		Root: root, CPUs: 8, MemoryMB: 4096,
		Set: map[string]bool{"root": true, "cpus": true, "memory-mb": true},
	}
	code, err := initRun(options, bufio.NewReader(strings.NewReader("")), false)
	if code == 0 || err == nil || !strings.Contains(err.Error(), "exige une confirmation explicite") || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("non-interactive full-CPU setup = %d, %v; want explicit confirmation error", code, err)
	}
	if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(statErr) {
		t.Fatalf("configuration was written without confirmation (stat error: %v)", statErr)
	}
}

func TestInitKeepsImplicitDefaultsOnSingleCPUHost(t *testing.T) {
	root := initTestProject(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 1, MemoryMB: 6000}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	opts := initOptions{Root: root, Yes: true, Set: map[string]bool{"root": true}}
	if code, err := initRun(opts, bufio.NewReader(strings.NewReader("")), false); code != 0 || err != nil {
		t.Fatalf("initRun = %d, %v", code, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.CPUs != 0 || manifest.MemoryMB != 0 {
		t.Fatalf("single-choice defaults = %d CPUs / %d MiB, want both implicit", manifest.CPUs, manifest.MemoryMB)
	}
}

func TestInitAutoSelectsSingleCPUWithoutPrompting(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	writeManifest(t, root, codebox.ProjectManifest{Runtime: string(codebox.RuntimeMicrosandbox), Isolation: string(codebox.IsolationFull), CPUs: 2, MemoryMB: 4096})
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 1, MemoryMB: 6000}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	var (
		code int
		err  error
	)
	// harness, VM, skills, no-skill confirmation, storage, MCPs, GitHub
	input := strings.Join([]string{"", "", "", "y", "", "n"}, "\n") + "\n"
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("initRun: code=%d err=%v out=\n%s", code, err, out)
	}
	if !strings.Contains(out, "sélectionné automatiquement") || strings.Contains(out, "processeurs [") {
		t.Fatalf("the sole CPU value must be stated without prompting: %q", out)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.CPUs != 0 || manifest.MemoryMB != 4096 {
		t.Fatalf("single CPU repair should reset only the CPU to its implicit default, got %d CPUs / %d MiB", manifest.CPUs, manifest.MemoryMB)
	}
}

func TestInitGitHubApprovalStaysOutOfProjectManifest(t *testing.T) {
	root := initTestProject(t)
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	var probeRoot, approvedRoot string
	githubInitProbeFn = func(gotRoot string) codebox.GitHubProjectStatus {
		probeRoot = gotRoot
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "owner",
			Rights:    codebox.GitHubRepoRightsOK,
		}
	}
	approveGitHubForProjectFn = func(gotRoot string) error {
		approvedRoot = gotRoot
		return nil
	}
	t.Cleanup(func() {
		githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove
	})
	out := captureStdout(t, func() {
		code, err := initRun(initOptions{
			Root: root, GitHub: true, Yes: true,
			Set: map[string]bool{"root": true, "github": true},
		}, bufio.NewReader(strings.NewReader("")), false)
		if code != 0 || err != nil {
			t.Fatalf("initRun: code=%d err=%v", code, err)
		}
	})
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if probeRoot != root || approvedRoot != canonicalRoot {
		t.Fatalf("verification root = %q, approval root = %q, want %q and canonical %q", probeRoot, approvedRoot, root, canonicalRoot)
	}
	if !strings.Contains(out, "l'agent peut push ses modifications sur une branche de owner/repo") || !strings.Contains(out, "Accord GitHub enregistré") {
		t.Fatalf("review must identify the repo and host-local approval: %q", out)
	}
	manifest, err := os.ReadFile(codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(manifest)), "github") {
		t.Fatalf("GitHub approval or origin leaked into project manifest: %s", manifest)
	}
}

func TestInitGitHubWorkflowRejectsNonMicrosandboxRuntime(t *testing.T) {
	root := initTestProject(t)
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "owner",
			Rights:    codebox.GitHubRepoRightsOK,
		}
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() {
		githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove
	})
	code, err := initRun(initOptions{
		Root: root, Runtime: "agent-vm", GitHub: true, Yes: true,
		Set: map[string]bool{"root": true, "runtime": true, "github": true},
	}, bufio.NewReader(strings.NewReader("")), false)
	want := "exige le runtime microsandbox"
	if runtime.GOOS == "windows" {
		want = "agent-vm est réservé à macOS/Linux"
	}
	if code == 0 || err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("non-Microsandbox GitHub workflow: code=%d err=%v", code, err)
	}
	if approved {
		t.Fatal("GitHub approval must not be persisted after runtime validation fails")
	}
}

// TestInitNoOriginShowsCase2Screen pins #169 case 2: a project not linked to
// GitHub gets its own screen and continues by default. It also pins #155: the
// run completes instead of failing after the last screen with the answers lost.
func TestInitNoOriginShowsCase2Screen(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{}
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })
	// Skills, no-skill confirmation, storage, MCPs, GitHub (continue), apply.
	input := strings.Join([]string{"", "", "", "", "", ""}, "\n") + "\n"
	var (
		code int
		err  error
	)
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("initRun: code=%d err=%v out=\n%s", code, err, out)
	}
	if !strings.Contains(out, "Ce projet n'est pas relié à GitHub.") {
		t.Fatalf("the case-2 screen must appear: %q", out)
	}
	if strings.Contains(out, "droits vérifiés") {
		t.Fatalf("no approval screen may appear without an origin: %q", out)
	}
	if approved {
		t.Fatal("no approval may be recorded when there is no GitHub link")
	}
	if _, err := os.Stat(codebox.ProjectManifestPath(root)); err != nil {
		t.Fatalf("the project must still be configured: %v", err)
	}
}

// TestInitNoTokenShowsCase3Screen pins #169 case 3: a project with a repo but
// no stored token gets its own screen and defers by default.
func TestInitNoTokenShowsCase3Screen(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
		}
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })
	// Skills, no-skill confirmation, storage, MCPs, GitHub (later), apply.
	input := strings.Join([]string{"", "", "", "", "", ""}, "\n") + "\n"
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("initRun: code=%d err=%v out=\n%s", code, err, out)
	}
	if !strings.Contains(out, "Aucun token GitHub n'est enregistré sur ce poste.") {
		t.Fatalf("the case-3 screen must appear: %q", out)
	}
	if approved {
		t.Fatal("no approval may be recorded without a stored token")
	}
}

// TestInitApprovedGitHubShowsCase1Screen pins #169 case 1: with a usable origin
// and a token that can read and push, the approved screen is shown, defaults to
// Oui, and a Yes completes the run with the approval recorded on this host only
// (never in the manifest).
func TestInitApprovedGitHubShowsCase1Screen(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	var probeRoots []string
	githubInitProbeFn = func(gotRoot string) codebox.GitHubProjectStatus {
		probeRoots = append(probeRoots, gotRoot)
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "kai",
			Rights:    codebox.GitHubRepoRightsOK,
		}
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })
	// Harness, VM, skills, no-skill confirmation, storage, MCPs, GitHub (O).
	input := strings.Join([]string{"", "", "", "y", "", "o"}, "\n") + "\n"
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("a Yes with verified rights must complete the run: code=%d err=%v out=\n%s", code, err, out)
	}
	if !strings.Contains(out, "Repo détecté : github.com/owner/repo") || !strings.Contains(out, "Token GitHub : compte kai, droits vérifiés sur ce repo ✅") {
		t.Fatalf("the approved case-1 screen must show the repo and verified account: %q", out)
	}
	if !approved {
		t.Fatal("a Yes must record the host-local approval")
	}
	if len(probeRoots) < 1 {
		t.Fatalf("the origin must be verified at question time, got %d calls", len(probeRoots))
	}
	if _, err := os.Stat(codebox.ProjectManifestPath(root)); err != nil {
		t.Fatalf("the project must still be configured: %v", err)
	}
}

// TestInitCase4InsufficientRightsAllowsReverify pins #169 case 4: a token
// without the needed rights shows the cause-specific screen, and [R] re-probes
// without leaving the wizard. After the fix it proceeds to the approved screen.
func TestInitCase4InsufficientRightsAllowsReverify(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	calls := 0
	status := codebox.GitHubProjectStatus{
		Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
		HasOrigin: true,
		HasToken:  true,
		Login:     "kai",
		Rights:    codebox.GitHubRepoRightsInsufficient,
	}
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		calls++
		if calls >= 2 {
			status.Rights = codebox.GitHubRepoRightsOK
		}
		return status
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })
	// Harness, VM, skills, no-skill confirmation, storage, MCPs, GitHub (R then O).
	input := strings.Join([]string{"", "", "", "y", "", "r", "o"}, "\n") + "\n"
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("a re-verify followed by a Yes must complete the run: code=%d err=%v out=\n%s", code, err, out)
	}
	if !strings.Contains(out, "Votre token n'a pas les droits nécessaires.") {
		t.Fatalf("the case-4 cause must be stated: %q", out)
	}
	if !approved {
		t.Fatal("after re-verify approves, the host-local approval must be recorded")
	}
	if calls < 2 {
		t.Fatalf("Revérifier must re-probe without leaving the wizard, got %d probes", calls)
	}
}

// TestInitCase4ContinueWithoutGitHub pins the case-4 exit: continuing without
// GitHub keeps the run going and records no approval.
func TestInitCase4ContinueWithoutGitHub(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "kai",
			Rights:    codebox.GitHubRepoRightsInsufficient,
		}
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })
	// Harness, VM, skills, no-skill confirmation, storage, MCPs, GitHub (continue).
	input := strings.Join([]string{"", "", "", "y", "", "c"}, "\n") + "\n"
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("continuing without GitHub must complete the run: code=%d err=%v out=\n%s", code, err, out)
	}
	if !strings.Contains(out, "Votre token n'a pas les droits nécessaires.") {
		t.Fatalf("the case-4 cause must be stated: %q", out)
	}
	if approved {
		t.Fatal("no approval may be recorded when the user continues without GitHub")
	}
}

// TestInitGitHubFlagFailsLoudlyWithoutOrigin pins the flag contract: an
// explicit --github is an error, never a silent skip.
func TestInitGitHubFlagFailsLoudlyWithoutOrigin(t *testing.T) {
	assertFlagRefused := func(t *testing.T, status codebox.GitHubProjectStatus, want string) {
		t.Helper()
		root := initTestProject(t)
		originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
		githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return status }
		approved := false
		approveGitHubForProjectFn = func(string) error { approved = true; return nil }
		t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })
		code, err := initRun(initOptions{
			Root: root, GitHub: true, Yes: true,
			Set: map[string]bool{"root": true, "github": true},
		}, bufio.NewReader(strings.NewReader("")), false)
		if code == 0 || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("--github must fail with %q: code=%d err=%v", want, code, err)
		}
		if approved {
			t.Fatal("a refused --github must not record a host-local approval")
		}
		if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(statErr) {
			t.Fatalf("a refused --github must leave nothing on disk (stat error: %v)", statErr)
		}
	}

	remote := codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"}
	assertFlagRefused(t, codebox.GitHubProjectStatus{}, "pas d'origine distante lisible")
	assertFlagRefused(t, codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true}, "aucun token GitHub n'est enregistré")
	assertFlagRefused(t, codebox.GitHubProjectStatus{
		Remote: remote, HasOrigin: true, HasToken: true, Rights: codebox.GitHubRepoRightsInsufficient,
	}, "droits nécessaires")
}

// TestAskInitQuestionsHuhOffersGitHubOnlyWhenUsable pins the huh form's half
// of #155: the approval field is built only when the preflight resolves, and
// a failed preflight forces the workflow off instead of letting the post-form
// check destroy the session. huhRun is stubbed, so this exercises the
// construction logic without a terminal.
func TestAskInitQuestionsHuhOffersGitHubOnlyWhenUsable(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalRun := huhRun
	huhRun = func(*huh.Form) error { return nil }
	t.Cleanup(func() { huhRun = originalRun })
	originalProbe := githubInitProbeFn
	t.Cleanup(func() { githubInitProbeFn = originalProbe })
	opts := initOptions{
		Root: root, Set: map[string]bool{"root": true},
		hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 16384,
	}

	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{}
	}
	answers, err := askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatalf("askInitQuestionsHuh: %v", err)
	}
	if answers.GitHubWorkflow || answers.GitHubRemote.Repo != "" {
		t.Fatalf("an unusable origin must leave the workflow off with no stashed remote: %+v", answers)
	}

	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "kai",
			Rights:    codebox.GitHubRepoRightsOK,
		}
	}
	answers, err = askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatalf("askInitQuestionsHuh: %v", err)
	}
	if answers.GitHubRemote.Repo != "owner/repo" {
		t.Fatalf("a usable origin must be stashed for the review, got %+v", answers)
	}
}

// huhRun is stubbed, so this pins only the manifest seeding the form starts
// from (#625): a manifest holding withdrawn ids (context7, playwright) must
// reach the form unchanged and stay implicit, so --replace does not rewrite
// it. The Huh wizard no longer shows an MCP screen.
func TestAskInitQuestionsHuhMCPSeedingAndWithdrawnRetention(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalRun := huhRun
	huhRun = func(*huh.Form) error { return nil }
	t.Cleanup(func() { huhRun = originalRun })
	opts := initOptions{
		Root: root, Set: map[string]bool{"root": true},
		hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 16384,
	}

	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		MCPConnectors:   []string{"context7", "playwright"},
		SkillsLocalOnly: true,
	}); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	seeded := seedInitAnswersFromManifest(opts, codebox.InitAnswers{Root: root})
	answers, err := askInitQuestionsHuh(opts, seeded)
	if err != nil {
		t.Fatalf("askInitQuestionsHuh with manifest: %v", err)
	}
	if !equalStringSlices(answers.MCPConnectors, []string{"context7", "playwright"}) {
		t.Fatalf("withdrawn manifest ids must be retained through the form, got %v", answers.MCPConnectors)
	}
	if answers.MCPsSet {
		t.Fatal("an unchanged legacy selection must not be flagged as a new selection (MCPsSet false)")
	}
}

// TestInitNonTTYNamesWhatIsMissing pins the P12 acceptance item: with no
// terminal the command must never wait. It fails and says which input is
// missing, so a script can supply it next time.
func TestInitNonTTYNamesWhatIsMissing(t *testing.T) {
	root := initTestProject(t)
	// Run FROM the project so the "nothing was written" assertion checks the
	// directory a regressed run would actually write to, instead of the test
	// package directory inside the real checkout.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	// No --root: the one answer that cannot be defaulted from nothing.
	code, err := initRun(initOptions{Set: map[string]bool{}}, bufio.NewReader(strings.NewReader("")), false)
	if code != 1 || err == nil {
		t.Fatalf("a non-TTY run without --root must fail: code=%d err=%v", code, err)
	}
	for _, want := range []string{"aucun terminal disponible", "--root", "--yes", "--isolation"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the failure must mention %q: %v", want, err)
		}
	}
	// And nothing was written.
	if _, err := os.Stat(filepath.Join(root, ".codebox")); !os.IsNotExist(err) {
		t.Fatalf("a failed run must not write anything (stat err = %v)", err)
	}
}

func TestSeedInitAnswersFromMissingManifestResetsPreviousProjectValues(t *testing.T) {
	root := initTestProject(t)
	previous := codebox.InitAnswers{
		Root: root, Runtime: codebox.RuntimeAgentVM, Isolation: codebox.IsolationBackend,
		Model: "previous/model", CPUs: 4, MemoryMB: 8192, CredentialRef: "previous",
		GitHubWorkflow: true, GitHubRemote: codebox.GitHubRemote{Repo: "previous/repo"},
		MCPConnectors: []string{"context7"}, MCPsSet: true,
		Skills: []string{"official/rgaa"}, SkillsSet: true,
		SkillsLocalOnly: true, SkillsLocalOnlySet: true,
	}
	got := seedInitAnswersFromManifest(initOptions{Set: map[string]bool{}}, previous)
	if got.Runtime != "" || got.Isolation != "" || got.Model != "" || got.CPUs != 0 || got.MemoryMB != 0 || got.CredentialRef != "" ||
		got.GitHubWorkflow || got.GitHubRemote.Repo != "" || len(got.MCPConnectors) != 0 || got.MCPsSet ||
		len(got.Skills) != 0 || got.SkillsSet || got.SkillsLocalOnly || got.SkillsLocalOnlySet {
		t.Fatalf("answers from previous project leaked into unconfigured root: %+v", got)
	}
}

// TestInitNonTTYWithAllInputsWritesTheManifest pins the scriptable path: every
// answer on the command line, no terminal, no prompt.
func TestInitNonTTYWithAllInputsWritesTheManifest(t *testing.T) {
	stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
	root := initTestProject(t)
	out := captureStdout(t, func() {
		code, err := initRun(initOptions{
			Root: root, Isolation: "backend", CPUs: 4, MemoryMB: 2048,
			Model:   "albert/ministral-3-8b-instruct-2512",
			Replace: true, Yes: true,
			MCPConnectors: []string{"chrome-devtools"},
			Set:           map[string]bool{"root": true, "isolation": true, "model": true, "cpus": true, "memory-mb": true, "mcps": true},
		}, bufio.NewReader(strings.NewReader("")), false)
		if code != 0 || err != nil {
			t.Fatalf("initRun: code=%d err=%v", code, err)
		}
	})
	if !strings.Contains(out, "Récapitulatif de la configuration du projet") {
		t.Fatalf("the review must be printed even without a terminal: %q", out)
	}
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatalf("the manifest must be written and readable: %v", err)
	}
	if pm.CPUs != 4 || pm.MemoryMB != 2048 || pm.Isolation != string(codebox.IsolationBackend) || pm.Model != "albert/ministral-3-8b-instruct-2512" {
		t.Fatalf("manifest = %+v", pm)
	}
	if strings.Join(pm.MCPConnectors, ",") != "chrome-devtools" {
		t.Fatalf("MCP connectors = %v", pm.MCPConnectors)
	}
}

func TestParseInitMCPFlags(t *testing.T) {
	opts, err := parseInitArgs([]string{"--root", ".", "--mcp", "context7", "--mcp", "data-gouv"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.Set["mcps"] || strings.Join(opts.MCPConnectors, ",") != "context7,data-gouv" {
		t.Fatalf("options = %+v", opts)
	}
	if _, err := parseInitArgs([]string{"--clear-mcps", "--mcp", "context7"}); err == nil {
		t.Fatal("--clear-mcps and --mcp must be mutually exclusive")
	}
}

func TestClearingContext7SelectionRevokesItsHostApproval(t *testing.T) {
	originalRevoke := revokeMCPBindingFn
	guestRevoked := false
	revokeMCPBindingFn = func(context.Context, string, codebox.CredentialKind) (bool, bool, error) {
		guestRevoked = true
		return false, false, nil
	}
	t.Cleanup(func() { revokeMCPBindingFn = originalRevoke })
	root := initTestProject(t)
	stateDir := stubMCPBindingStateDir(t)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{MCPConnectors: []string{"context7"}}); err != nil {
		t.Fatal(err)
	}
	project, err := codebox.DiscoverProject(root)
	if err != nil {
		t.Fatal(err)
	}
	instance := project.InstanceName()
	approvalPath := codebox.BindingApprovalsPath(stateDir, instance)
	if err := codebox.ApproveBinding(codebox.DefaultFS, approvalPath, codebox.CredentialContext7); err != nil {
		t.Fatal(err)
	}
	code, err := initRun(initOptions{
		Root: root, Replace: true, Yes: true,
		Set: map[string]bool{"root": true, "mcps": true, "clear-mcps": true},
	}, bufio.NewReader(strings.NewReader("")), false)
	if code != 0 || err != nil {
		t.Fatalf("initRun: code=%d err=%v", code, err)
	}
	approvals, err := codebox.ReadBindingApprovals(codebox.DefaultFS, approvalPath)
	if err != nil {
		t.Fatal(err)
	}
	if approvals.Approves(codebox.CredentialContext7) {
		t.Fatal("Context7 approval remained after the selected connector was removed")
	}
	if !guestRevoked {
		t.Fatal("guest Context7 binding was not revoked")
	}
}

func TestContext7RevocationFailureKeepsSelectionForRetry(t *testing.T) {
	originalRevoke := revokeMCPBindingFn
	callCount := 0
	revokeMCPBindingFn = func(context.Context, string, codebox.CredentialKind) (bool, bool, error) {
		callCount++
		if callCount == 1 {
			return false, false, fmt.Errorf("simulated guest revoke failure")
		}
		return true, true, nil
	}
	t.Cleanup(func() { revokeMCPBindingFn = originalRevoke })
	root := initTestProject(t)
	stateDir := stubMCPBindingStateDir(t)
	manifestPath := codebox.ProjectManifestPath(root)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, manifestPath, codebox.ProjectManifest{MCPConnectors: []string{"context7"}}); err != nil {
		t.Fatal(err)
	}
	project, err := codebox.DiscoverProject(root)
	if err != nil {
		t.Fatal(err)
	}
	approvalPath := codebox.BindingApprovalsPath(stateDir, project.InstanceName())
	if err := codebox.ApproveBinding(codebox.DefaultFS, approvalPath, codebox.CredentialContext7); err != nil {
		t.Fatal(err)
	}
	clear := initOptions{
		Root: root, Replace: true, Yes: true,
		Set: map[string]bool{"root": true, "mcps": true, "clear-mcps": true},
	}
	if code, err := initRun(clear, bufio.NewReader(strings.NewReader("")), false); code == 0 || err == nil {
		t.Fatalf("failed revocation should fail init, got code=%d err=%v", code, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, manifestPath)
	if err != nil || !containsConnector(manifest.MCPConnectors, "context7") {
		t.Fatalf("selection after failed revocation = %v, %v; want context7 retained for retry", manifest.MCPConnectors, err)
	}
	if code, err := initRun(clear, bufio.NewReader(strings.NewReader("")), false); code != 0 || err != nil {
		t.Fatalf("retry init: code=%d err=%v", code, err)
	}
	manifest, err = codebox.ReadProjectManifest(codebox.DefaultFS, manifestPath)
	if err != nil || containsConnector(manifest.MCPConnectors, "context7") || callCount != 2 {
		t.Fatalf("selection after successful retry = %v, calls=%d, err=%v", manifest.MCPConnectors, callCount, err)
	}
}

// TestClearingContext7OnNonMicrosandboxRuntimeStillAttemptsGuestRevocation
// pins that deselection attempts the guest revoke even when the recorded
// runtime is not Microsandbox: the recorded runtime can lag a runtime switch,
// and a preserved sandbox from the previous runtime would otherwise keep its
// stale proxy registration. The revoke itself reports revoked=false for a
// nonexistent instance, so the attempt is safe.
func TestClearingContext7OnNonMicrosandboxRuntimeStillAttemptsGuestRevocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agent-vm is not supported on Windows")
	}
	originalRevoke := revokeMCPBindingFn
	revokeCalls := 0
	revokeMCPBindingFn = func(context.Context, string, codebox.CredentialKind) (bool, bool, error) {
		revokeCalls++
		return false, false, nil
	}
	t.Cleanup(func() { revokeMCPBindingFn = originalRevoke })
	root := initTestProject(t)
	stateDir := stubMCPBindingStateDir(t)
	manifestPath := codebox.ProjectManifestPath(root)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, manifestPath, codebox.ProjectManifest{
		Runtime: string(codebox.RuntimeAgentVM), MCPConnectors: []string{"context7"},
	}); err != nil {
		t.Fatal(err)
	}
	project, err := codebox.DiscoverProject(root)
	if err != nil {
		t.Fatal(err)
	}
	approvalPath := codebox.BindingApprovalsPath(stateDir, project.InstanceName())
	if err := codebox.ApproveBinding(codebox.DefaultFS, approvalPath, codebox.CredentialContext7); err != nil {
		t.Fatal(err)
	}
	code, err := initRun(initOptions{
		Root: root, Replace: true, Yes: true,
		Set: map[string]bool{"root": true, "mcps": true, "clear-mcps": true},
	}, bufio.NewReader(strings.NewReader("")), false)
	if code != 0 || err != nil || revokeCalls != 1 {
		t.Fatalf("non-Microsandbox deselection: code=%d err=%v revoke calls=%d", code, err, revokeCalls)
	}
	approvals, err := codebox.ReadBindingApprovals(codebox.DefaultFS, approvalPath)
	if err != nil || approvals.Approves(codebox.CredentialContext7) {
		t.Fatalf("Context7 approval after deselection = %+v, %v", approvals, err)
	}
}

// TestClearingContext7WhenControlPlaneUnreachableProceedsWithWarning pins
// the availability contract: an agent-vm-only user with no reachable Microsandbox
// control plane must still be able to deselect the connector. The host
// approval revocation is the primary authorization, and the stale guest
// registration is inert without it, so an unverifiable lookup must warn and
// proceed rather than block the deselection forever.
func TestClearingContext7WhenControlPlaneUnreachableProceedsWithWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agent-vm is not supported on Windows")
	}
	originalRevoke := revokeMCPBindingFn
	revokeMCPBindingFn = func(context.Context, string, codebox.CredentialKind) (bool, bool, error) {
		return false, false, fmt.Errorf("%w: Microsandbox control plane unavailable", codebox.ErrLookupFailed)
	}
	t.Cleanup(func() { revokeMCPBindingFn = originalRevoke })
	root := initTestProject(t)
	stateDir := stubMCPBindingStateDir(t)
	manifestPath := codebox.ProjectManifestPath(root)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, manifestPath, codebox.ProjectManifest{
		Runtime: string(codebox.RuntimeAgentVM), MCPConnectors: []string{"context7"},
	}); err != nil {
		t.Fatal(err)
	}
	project, err := codebox.DiscoverProject(root)
	if err != nil {
		t.Fatal(err)
	}
	approvalPath := codebox.BindingApprovalsPath(stateDir, project.InstanceName())
	if err := codebox.ApproveBinding(codebox.DefaultFS, approvalPath, codebox.CredentialContext7); err != nil {
		t.Fatal(err)
	}
	code, err := initRun(initOptions{
		Root: root, Replace: true, Yes: true,
		Set: map[string]bool{"root": true, "mcps": true, "clear-mcps": true},
	}, bufio.NewReader(strings.NewReader("")), false)
	if code != 0 || err != nil {
		t.Fatalf("unreachable control plane must not block deselection: code=%d err=%v", code, err)
	}
	approvals, err := codebox.ReadBindingApprovals(codebox.DefaultFS, approvalPath)
	if err != nil || approvals.Approves(codebox.CredentialContext7) {
		t.Fatalf("Context7 approval after deselection = %+v, %v", approvals, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, manifestPath)
	if err != nil || containsConnector(manifest.MCPConnectors, "context7") {
		t.Fatalf("selection after deselection = %v, %v; want context7 removed", manifest.MCPConnectors, err)
	}
}

// TestInitPartialWizardKeepsSuppliedAnswers pins the partial-wizard rule
// without a review screen (#333): with root, storage, MCP and GitHub supplied,
// only the harness, VM and skills steps ask, and the run applies directly while
// the supplied choices stay in the manifest.
func TestInitPartialWizardKeepsSuppliedAnswers(t *testing.T) {
	root := initTestProject(t)
	originalCatalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	t.Cleanup(func() { projectSkillCatalogueFn = originalCatalogue })
	stubInitSkillResolver(t)
	opts := initOptions{
		Root: root, MCPConnectors: []string{},
		Set: map[string]bool{"root": true, "skills-storage": true, "mcps": true, "github": true},
	}
	// Harness and VM keep their defaults; the skills answer is the only
	// decision this run takes.
	input := "\n\nsecurite-developpement\n"
	code, err := initRun(opts, bufio.NewReader(strings.NewReader(input)), true)
	if code != 0 || err != nil {
		t.Fatalf("partial wizard: code=%d err=%v", code, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil || len(manifest.Skills) != 1 || manifest.Skills[0] != "official/securite-developpement" || len(manifest.MCPConnectors) != 0 || manifest.SkillsLocalOnly {
		t.Fatalf("supplied choices were not retained: %+v, %v", manifest, err)
	}
}

// TestInitSavesLastSkills pins #663: an interactive init remembers its skill
// selection in the user settings; a --yes run leaves it untouched.
func TestInitSavesLastSkills(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	saveLastSkillsFn = saveLastSkills // initTestProject stubs it out; restored by its cleanup
	originalCatalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	t.Cleanup(func() { projectSkillCatalogueFn = originalCatalogue })
	stubInitSkillResolver(t)

	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{GitName: "Keep Me"}); err != nil {
		t.Fatal(err)
	}

	// Interactive: harness and VM keep their defaults, two skills chosen.
	opts := initOptions{
		Root: root, MCPConnectors: []string{},
		Set: map[string]bool{"root": true, "skills-storage": true, "mcps": true, "github": true},
	}
	want := []string{"official/securite-developpement", "official/rgaa"}
	captureStdout(t, func() {
		code, err := initRun(opts, bufio.NewReader(strings.NewReader("\n\nsecurite-developpement,rgaa\n")), true)
		if code != 0 || err != nil {
			t.Fatalf("interactive init: code=%d err=%v", code, err)
		}
	})
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStringSlices(us.LastSkills, want) {
		t.Fatalf("lastSkills = %v, want %v", us.LastSkills, want)
	}
	if us.GitName != "Keep Me" {
		t.Fatalf("other settings must survive the write, gitName = %q", us.GitName)
	}

	// --yes with a terminal and a different selection: lastSkills unchanged.
	yesOpts := initOptions{
		Root: root, Replace: true, Yes: true, MCPConnectors: []string{},
		Skills: []string{"official/anssi-guides"},
		Set:    map[string]bool{"root": true, "skills": true, "skills-storage": true, "mcps": true, "github": true},
	}
	captureStdout(t, func() {
		code, err := initRun(yesOpts, bufio.NewReader(strings.NewReader("")), true)
		if code != 0 || err != nil {
			t.Fatalf("--yes init: code=%d err=%v", code, err)
		}
	})
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil || !equalStringSlices(pm.Skills, []string{"official/anssi-guides"}) {
		t.Fatalf("--yes run must have applied its own selection: %v, %v", pm.Skills, err)
	}
	us, err = codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStringSlices(us.LastSkills, want) {
		t.Fatalf("--yes run changed lastSkills to %v, want %v", us.LastSkills, want)
	}
}

// TestInitInteractiveUsesDefaultsOnEmptyAnswers pins that pressing enter
// through the questions is a valid path: every question has a default, and the
// engine's defaults are what get written. The expert settings (runtime,
// isolation, resources) are not part of the questions (#333), and the answers
// apply without a review screen.
func TestInitInteractiveUsesDefaultsOnEmptyAnswers(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	input := root + "\n\n\n\n\n\n\n" // root, harness, VM, skills, no-skill confirmation, storage, GitHub continue
	out := captureStdout(t, func() {
		code, err := initRun(initOptions{Set: map[string]bool{}}, bufio.NewReader(strings.NewReader(input)), true)
		if code != 0 || err != nil {
			t.Fatalf("initRun: code=%d err=%v", code, err)
		}
	})
	if strings.Contains(out, "Sharing mode") || strings.Contains(out, "Guest resources") || strings.Contains(out, "Credential") {
		t.Fatalf("the expert settings must not be asked in the default path (#170): %q", out)
	}
	if strings.Contains(out, "Appliquer ?") {
		t.Fatalf("no review gate may be shown (#333): %q", out)
	}
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if pm.Isolation != string(codebox.IsolationFull) {
		t.Fatalf("an empty answer must take the default, got %q", pm.Isolation)
	}
	if pm.CPUs != 0 || pm.MemoryMB != 0 {
		t.Fatalf("the default sizing must be left unset in the manifest, got %d/%d", pm.CPUs, pm.MemoryMB)
	}
	if len(pm.MCPConnectors) != 0 {
		t.Fatalf("a fresh project must have no MCP, got %v", pm.MCPConnectors)
	}
}

func TestInitReplaceHandlesInvalidInheritedSettings(t *testing.T) {
	for _, kind := range []string{"cpus", "memory", "runtime", "tart-removed", "tart-default-enter", "agent-vm-windows"} {
		t.Run(kind, func(t *testing.T) {
			if strings.HasSuffix(kind, "-windows") && runtime.GOOS != "windows" {
				t.Skip("host-incompatible runtime cases run on Windows CI")
			}
			root := initTestProject(t)
			manifest := codebox.ProjectManifest{Runtime: "microsandbox", Isolation: "full", CPUs: 2, MemoryMB: 4096, CredentialRef: "retained-ref"}
			switch kind {
			case "cpus":
				manifest.CPUs = 64
			case "memory":
				manifest.MemoryMB = 524288
			case "runtime":
				manifest.Runtime = "removed-runtime"
			case "tart-removed", "tart-default-enter":
				manifest.Runtime = "tart"
			case "agent-vm-windows":
				manifest.Runtime = "agent-vm"
			}
			writeManifest(t, root, manifest)
			stubCatalogueCheck(t, func(_, model string) (string, error) { return "", nil })
			opts := initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true, "github": true, "skills": true, "skills-storage": true, "mcps": true}}
			// Only an invalid runtime is repaired interactively. An invalid CPU or
			// memory value fails with the flag that fixes it, and writes nothing.
			if flag := map[string]string{"cpus": "--cpus", "memory": "--memory-mb"}[kind]; flag != "" {
				code, err := initRun(opts, bufio.NewReader(strings.NewReader("\n\n")), true) // harness, VM
				if code != 1 || err == nil || !strings.Contains(err.Error(), flag) {
					t.Fatalf("inherited %s must fail naming %s: code=%d, %v", kind, flag, code, err)
				}
				got, _ := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
				if got.CPUs != manifest.CPUs || got.MemoryMB != manifest.MemoryMB {
					t.Fatalf("a refused repair must not write: %+v", got)
				}
				return
			}
			// An unusable runtime reopens the VM step (removed runtimes such as
			// tart on all hosts, and agent-vm on Windows).
			input := "\nmicrosandbox\n" // harness, VM
			if kind == "tart-default-enter" {
				input = "\n\n" // harness, pressing Enter defaults to microsandbox without looping
			}
			code, err := initRun(opts, bufio.NewReader(strings.NewReader(input)), true)
			if err != nil || code != 0 {
				t.Fatalf("inherited %s cannot be repaired: code=%d, %v", kind, code, err)
			}
			got, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
			if err != nil || got.Runtime != "microsandbox" || got.CPUs != 2 || got.MemoryMB != 4096 || got.Model != "" || got.CredentialRef != "retained-ref" {
				t.Fatalf("repair not applied: %+v, %v", got, err)
			}
		})
	}
}

// TestInitReplaceInvalidInheritedModelFailsWithFlagHint pins #658: with the
// expert screens gone, an inherited model the catalogue rejects is not
// repaired interactively; init --replace fails with the cause and names
// --model, and writes nothing.
func TestInitReplaceInvalidInheritedModelFailsWithFlagHint(t *testing.T) {
	root := initTestProject(t)
	manifest := codebox.ProjectManifest{Runtime: "microsandbox", Isolation: "full", CPUs: 2, MemoryMB: 4096, Model: "albert/removed"}
	writeManifest(t, root, manifest)
	stubCatalogueCheck(t, func(_, model string) (string, error) {
		if model == "albert/removed" {
			return "", fmt.Errorf("model removed from catalogue")
		}
		return "", nil
	})
	opts := initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true, "github": true, "skills": true, "skills-storage": true, "mcps": true}}
	// harness, VM, then what the removed expert screen would have accepted.
	code, err := initRun(opts, bufio.NewReader(strings.NewReader("\n\n\n\n\ndéfaut\n")), true)
	if code != 1 || err == nil || !strings.Contains(err.Error(), "--model") || !strings.Contains(err.Error(), "model removed from catalogue") {
		t.Fatalf("init --replace must fail naming --model and the cause: code=%d, %v", code, err)
	}
	got, readErr := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if readErr != nil || got.Model != manifest.Model {
		t.Fatalf("a refused repair must leave the manifest unchanged: %+v, %v", got, readErr)
	}
}

func TestCatalogueValidationAcceptsMinistralAndRejectsOCR(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-albert-key" {
			t.Errorf("catalogue request missing the configured credential")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"ministral-3-8b-instruct-2512","type":"image-text-to-text","max_context_length":262144,"aliases":["openweight-small"]},{"id":"lightonocr-2-1b","type":"image-text-to-text","max_context_length":16384,"aliases":[]}]}`))
	}))
	defer server.Close()
	setupTestEnv(t)
	originalKey, originalFetch := catalogueModelAPIKeyFn, catalogueModelFetchFn
	catalogueModelAPIKeyFn = func(string) (string, error) { return "test-albert-key", nil }
	catalogueModelFetchFn = func(ctx context.Context, client *http.Client, apiKey, _ string) (codebox.Catalogue, error) {
		return codebox.FetchCatalogue(ctx, client, apiKey, server.URL)
	}
	t.Cleanup(func() {
		catalogueModelAPIKeyFn, catalogueModelFetchFn = originalKey, originalFetch
	})
	for _, tc := range []struct {
		model string
		valid bool
	}{
		{model: "ministral-3-8b-instruct-2512", valid: true},
		{model: "albert/ministral-3-8b-instruct-2512", valid: true},
		{model: "lightonocr-2-1b", valid: false},
	} {
		_, err := catalogueModelWarningForRoot(t.TempDir(), tc.model)
		if (err == nil) != tc.valid {
			t.Errorf("model %q validation error = %v, want valid=%v", tc.model, err, tc.valid)
		}
	}
}

func TestInitInvalidInheritedSettingsStillRejectNonInteractiveAndEOF(t *testing.T) {
	for _, mode := range []string{"non-interactive", "yes", "eof"} {
		t.Run(mode, func(t *testing.T) {
			root := initTestProject(t)
			before := codebox.ProjectManifest{Runtime: "microsandbox", Isolation: "full", CPUs: 64, MemoryMB: 4096}
			writeManifest(t, root, before)
			opts := initOptions{Root: root, Replace: true, Yes: mode == "yes", Set: map[string]bool{"root": true, "github": true, "skills": true, "skills-storage": true, "mcps": true}}
			code, err := initRun(opts, bufio.NewReader(strings.NewReader("")), mode != "non-interactive")
			if code == 0 || err == nil {
				t.Fatal("invalid inherited setting must not be silently accepted")
			}
			if mode == "eof" && !strings.Contains(err.Error(), "aucune réponse") {
				t.Fatalf("expected EOF cancellation, got %v", err)
			}
			got, readErr := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
			if readErr != nil || got.CPUs != before.CPUs {
				t.Fatalf("rejected configuration modified manifest: %+v, %v", got, readErr)
			}
		})
	}
}

// TestInitRefusesWithdrawnMCPFlagValue pins that a withdrawn connector passed
// on the command line is rejected before any question runs.
func TestInitRefusesWithdrawnMCPFlagValue(t *testing.T) {
	root := initTestProject(t)
	code, err := initRun(initOptions{
		Root:          root,
		MCPConnectors: []string{"context7"},
		Set:           map[string]bool{"root": true, "mcps": true},
	}, bufio.NewReader(strings.NewReader("")), false)
	if code != 2 || err == nil {
		t.Fatalf("initRun with a withdrawn --mcp value: code=%d err=%v, want refusal before the first prompt", code, err)
	}
}

func TestInitBrowserMCPDoesNotEmitP03ConseilLine(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	stubInitSkillResolver(t)
	stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
	origHost, origHuh, origRun, origGH, origSkills := detectHostResourcesFn, wizardHuhFn, huhRun, githubInitProbeFn, projectSkillCatalogueFn
	t.Cleanup(func() {
		detectHostResourcesFn, wizardHuhFn, huhRun, githubInitProbeFn, projectSkillCatalogueFn = origHost, origHuh, origRun, origGH, origSkills
	})
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 36864}, nil
	}
	wizardHuhFn = func() bool { return true }
	huhRun = func(*huh.Form) error { return nil }
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) { return nil, nil }

	var code int
	var err error
	var stderr string
	stdout := captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			code, err = initRun(initOptions{
				Root:          root,
				Combined:      true,
				MCPConnectors: []string{"chrome-devtools"},
				Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
				Set:           map[string]bool{"root": true, "providers": true, "mcps": true},
			}, bufio.NewReader(strings.NewReader("")), true)
		})
	})
	if code != 0 || err != nil {
		t.Fatalf("initRun(chrome-devtools) = (%d, %v)", code, err)
	}
	for _, unwanted := range []string{"Conseil :", "Mesure P03", "aucune augmentation de mémoire"} {
		if strings.Contains(stdout, unwanted) || strings.Contains(stderr, unwanted) {
			t.Fatalf("init with chrome-devtools must not emit %q:\nstdout=%s\nstderr=%s", unwanted, stdout, stderr)
		}
	}
}

func TestInitSkillPromptShowsSixChoicesAndConfirmsEmptySelection(t *testing.T) {
	root := initTestProject(t)
	originalCatalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return []codebox.ProjectSkill{
			{ID: "official/securite-developpement"},
			{ID: "official/anssi-guides"},
			{ID: "official/rgaa"},
			{ID: "official/react-dsfr"},
			{ID: "official/lasuite-ui-kit"},
			{ID: "official/datagouv-apis"},
			{ID: "experimental/example", Name: "example", Description: "fixture", Experimental: true},
			{ID: "experimental/un-identifiant-vraiment-tres-long", Name: "long", Experimental: true,
				Description: "Rechercher sémantiquement dans une base de connaissances indexée — description volontairement très longue et accentuée pour dépasser quatre-vingts colonnes."},
		}, nil
	}
	t.Cleanup(func() { projectSkillCatalogueFn = originalCatalogue })
	answers := codebox.InitAnswers{Root: root}
	set := map[string]bool{
		"root": true, "runtime": true, "isolation": true, "model": true,
		"cpus": true, "memory-mb": true, "credential-ref": true, "github": true,
		"mcps": true,
	}
	input := "\nnone\nn\nrgaa\nversioned\n" // harness, then skills, confirmation, storage
	var got codebox.InitAnswers
	out := captureStdout(t, func() {
		var err error
		got, err = askInitQuestions(bufio.NewReader(strings.NewReader(input)), initOptions{Set: set}, answers)
		if err != nil {
			t.Fatalf("askInitQuestions: %v", err)
		}
	})
	if !got.SkillsSet || len(got.Skills) != 1 || got.Skills[0] != "official/rgaa" {
		t.Fatalf("selected skills = %+v", got)
	}
	for _, want := range []string{
		"Skills (facultatif)", "[x] securite-developpement", "[ ] anssi-guides",
		"[ ] rgaa", "[ ] react-dsfr", "[ ] lasuite-ui-kit", "[ ] datagouv-apis",
		"Aucune skill sélectionnée. Continuer sans skill ?",
		"Où enregistrer les skills ?", "règles de sécurité de l'État, issues des guides ANSSI",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("skills flow missing %q: %s", want, out)
		}
	}
	for _, unwanted := range []string{"experimental/presentation-docs", "experimental/example", "usage-ia-agents-etat"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("skills screen must not offer %q: %s", unwanted, out)
		}
	}
}

func TestInitLineWizardDefaultsSecuritySkillForNewProject(t *testing.T) {
	root := initTestProject(t)
	originalCatalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	t.Cleanup(func() { projectSkillCatalogueFn = originalCatalogue })
	set := map[string]bool{
		"root": true, "runtime": true, "isolation": true, "model": true,
		"cpus": true, "memory-mb": true, "credential-ref": true, "github": true,
		"mcps": true, "skills-storage": true,
	}
	var got codebox.InitAnswers
	out := captureStdout(t, func() {
		var err error
		got, err = askInitQuestions(bufio.NewReader(strings.NewReader("\n\n")), initOptions{Set: set}, codebox.InitAnswers{Root: root})
		if err != nil {
			t.Fatalf("askInitQuestions: %v", err)
		}
	})
	if !got.SkillsSet || !equalStringSlices(got.Skills, []string{"official/securite-developpement"}) {
		t.Fatalf("new-project default selection = %+v", got)
	}
	if !strings.Contains(out, "[x] securite-developpement") || !strings.Contains(out, "1 skill sélectionnée.") {
		t.Fatalf("default skill and count not shown: %s", out)
	}
}

func TestInitLineSkillPromptRetriesTyposAndRetainsOlderPins(t *testing.T) {
	root := initTestProject(t)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root),
		codebox.ProjectManifest{Skills: []string{"experimental/old-tool"}}); err != nil {
		t.Fatal(err)
	}
	originalCatalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	t.Cleanup(func() { projectSkillCatalogueFn = originalCatalogue })
	set := map[string]bool{
		"root": true, "runtime": true, "isolation": true, "model": true,
		"cpus": true, "memory-mb": true, "credential-ref": true, "github": true,
		"mcps": true, "skills-storage": true,
	}
	var got codebox.InitAnswers
	out := captureStdout(t, func() {
		var err error
		got, err = askInitQuestions(bufio.NewReader(strings.NewReader("\nnot-a-skill\nrgaa\n")), initOptions{Set: set}, codebox.InitAnswers{Root: root})
		if err != nil {
			t.Fatalf("askInitQuestions: %v", err)
		}
	})
	if !equalStringSlices(got.Skills, []string{"official/rgaa", "experimental/old-tool"}) {
		t.Fatalf("replacement selection = %v", got.Skills)
	}
	if !equalStringSlices(got.RetainedSkills, []string{"experimental/old-tool"}) {
		t.Fatalf("retained skills = %v, want the out-of-catalogue pin", got.RetainedSkills)
	}
	for _, want := range []string{"skill \"not-a-skill\" inconnue", "experimental/old-tool", "conservées si vous saisissez de nouveaux noms"} {
		if !strings.Contains(out, want) {
			t.Errorf("retry or retention message missing %q: %s", want, out)
		}
	}
}

func TestInitLineSkillPromptSkipsUnavailableCatalogue(t *testing.T) {
	root := initTestProject(t)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root),
		codebox.ProjectManifest{Skills: []string{"official/rgaa"}}); err != nil {
		t.Fatal(err)
	}
	originalCatalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return nil, errors.New("offline")
	}
	t.Cleanup(func() { projectSkillCatalogueFn = originalCatalogue })
	set := map[string]bool{
		"root": true, "runtime": true, "isolation": true, "model": true,
		"cpus": true, "memory-mb": true, "credential-ref": true, "github": true,
		"mcps": true,
	}
	var got codebox.InitAnswers
	out := captureStdout(t, func() {
		var err error
		got, err = askInitQuestions(bufio.NewReader(strings.NewReader("\nversioned\n")), initOptions{Set: set}, codebox.InitAnswers{Root: root})
		if err != nil {
			t.Fatalf("askInitQuestions: %v", err)
		}
	})
	if got.SkillsSet || !equalStringSlices(got.Skills, []string{"official/rgaa"}) {
		t.Fatalf("unavailable catalogue changed the current skills: %+v", got)
	}
	if !strings.Contains(out, "La sélection actuelle est conservée") || strings.Contains(out, "[ ] securite-developpement") {
		t.Fatalf("unavailable catalogue should skip skill choices: %s", out)
	}
}

// TestInitLineWizardAsksNoMCP guards #645: the plain-text wizard has no MCP
// step, so a fresh project gets no MCP and no MCP prompt is shown.
func TestInitLineWizardAsksNoMCP(t *testing.T) {
	root := initTestProject(t)
	set := map[string]bool{
		"root": true, "runtime": true, "skills": true, "skills-storage": true,
		"github": true,
	}
	var got codebox.InitAnswers
	out := captureStdout(t, func() {
		var err error
		got, err = askInitQuestions(bufio.NewReader(strings.NewReader("\n")), initOptions{Set: set}, codebox.InitAnswers{Root: root})
		if err != nil {
			t.Fatalf("askInitQuestions: %v", err)
		}
	})
	for _, forbidden := range []string{"MCP (facultatif)", "IDs MCP", "Continuer sans MCP", "data-gouv"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("wizard output should not contain %q: %s", forbidden, out)
		}
	}
	if len(got.MCPConnectors) != 0 || got.MCPsSet {
		t.Fatalf("fresh project should get no MCP: connectors=%v set=%v", got.MCPConnectors, got.MCPsSet)
	}
}

func TestConfirmNoInitSkillsRequiresAnAnswer(t *testing.T) {
	if proceed, err := confirmNoInitSkills(bufio.NewReader(strings.NewReader("\n"))); err != nil || !proceed {
		t.Fatalf("empty answer should accept the default yes: proceed=%v err=%v", proceed, err)
	}
	if proceed, err := confirmNoInitSkills(bufio.NewReader(strings.NewReader("n\n"))); err != nil || proceed {
		t.Fatalf("no answer should return to selection: proceed=%v err=%v", proceed, err)
	}
	if proceed, err := confirmNoInitSkills(bufio.NewReader(strings.NewReader(""))); err == nil || proceed {
		t.Fatalf("EOF must not count as confirmation: proceed=%v err=%v", proceed, err)
	}
}

func initSkillFixtureCatalogue() []codebox.ProjectSkill {
	catalogue := make([]codebox.ProjectSkill, 0, len(initSkillOrder))
	for _, id := range initSkillOrder {
		catalogue = append(catalogue, codebox.ProjectSkill{ID: id})
	}
	return catalogue
}

func TestPrintProjectSkillsFitsEightyColumns(t *testing.T) {
	entries := []codebox.ProjectSkill{
		{ID: "official/short", Description: "courte"},
		{ID: "experimental/un-identifiant-vraiment-tres-long", Experimental: true,
			Description: "Rechercher sémantiquement dans une base de connaissances indexée\net même sur plusieurs lignes — description volontairement très longue et accentuée pour dépasser quatre-vingts colonnes."},
		{ID: "wide/cjk", Description: strings.Repeat("é", 60)},
		{ID: "wide/cjk", Description: strings.Repeat("宽", 60)},
	}
	out := captureStdout(t, func() { printProjectSkills(entries) })
	if !utf8.ValidString(out) {
		t.Fatalf("truncated catalogue output must stay valid UTF-8: %q", out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != len(entries) {
		t.Fatalf("one line per entry, got %d for %d entries: %q", len(lines), len(entries), out)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 78 {
			t.Fatalf("catalogue line exceeds the 80-column terminal: %q", line)
		}
	}
}

func TestInitSeedsUnspecifiedAnswersFromExistingManifest(t *testing.T) {
	root := initTestProject(t)
	wizard := codebox.InitWizard{}
	plan, err := wizard.Plan(codebox.InitAnswers{
		Root: root, Runtime: codebox.RuntimeMicrosandbox, Isolation: codebox.IsolationBackend,
		Model: "test-model", CPUs: 3, MemoryMB: 2048, CredentialRef: "work",
		MCPConnectors: []string{"chrome-devtools"}, MCPsSet: true,
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if err := wizard.Apply(plan, false); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got := seedInitAnswersFromManifest(initOptions{Set: map[string]bool{}}, codebox.InitAnswers{Root: root})
	if got.Runtime != codebox.RuntimeMicrosandbox || got.Isolation != codebox.IsolationBackend || got.Model != "test-model" || got.CPUs != 3 || got.MemoryMB != 2048 || got.CredentialRef != "work" || strings.Join(got.MCPConnectors, ",") != "chrome-devtools" {
		t.Fatalf("seeded answers = %+v", got)
	}
}

// TestInitRefusesToReplaceWithoutTheFlag pins the guard at the CLI level: the
// engine refuses too, but the message has to reach the user before anything is
// written.
func TestInitRefusesToReplaceWithoutTheFlag(t *testing.T) {
	root := initTestProject(t)
	if _, err := (codebox.InitWizard{}).Plan(codebox.InitAnswers{Root: root}); err != nil {
		t.Fatal(err)
	}
	// First run creates the manifest.
	if _, err := initRun(initOptions{Root: root, Yes: true, Set: map[string]bool{"root": true}},
		bufio.NewReader(strings.NewReader("")), false); err != nil {
		t.Fatalf("first init: %v", err)
	}
	// Second run must refuse without --replace and must not print a misleading
	// "sera REMPLACÉ" review before refusing (#563).
	var err error
	var code int
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Yes: true, Set: map[string]bool{"root": true}},
			bufio.NewReader(strings.NewReader("")), false)
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("a second run must refuse without --replace: code=%d err=%v", code, err)
	}
	if strings.Contains(out, "sera REMPLACÉ") {
		t.Fatalf("refused init must not print 'sera REMPLACÉ' before failing:\n%s", out)
	}
	// With --replace it goes through.
	if _, err := initRun(initOptions{Root: root, Yes: true, Replace: true, Set: map[string]bool{"root": true}},
		bufio.NewReader(strings.NewReader("")), false); err != nil {
		t.Fatalf("init --replace: %v", err)
	}
}

func TestInitCombinedReplaceWarnsRecreateWhenHarnessChanges(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	stubInitSkillResolver(t)
	stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
	// Existing manifest omits harness (implicit default OpenCode).
	initial := codebox.ProjectManifest{
		SchemaVersion: 8,
		Runtime:       string(codebox.RuntimeMicrosandbox),
		Isolation:     string(codebox.IsolationFull),
		Model:         "albert/deepseek-v4-flash",
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), initial); err != nil {
		t.Fatal(err)
	}
	origHost, origHuh, origRun, origGH, origSkills := detectHostResourcesFn, wizardHuhFn, huhRun, githubInitProbeFn, projectSkillCatalogueFn
	t.Cleanup(func() {
		detectHostResourcesFn, wizardHuhFn, huhRun, githubInitProbeFn, projectSkillCatalogueFn = origHost, origHuh, origRun, origGH, origSkills
	})
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 4, MemoryMB: 8192}, nil
	}
	wizardHuhFn = func() bool { return true }
	huhRun = func(*huh.Form) error { return nil }
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) { return nil, nil }

	opts := initOptions{
		Root:      root,
		Combined:  true,
		Replace:   true,
		Harness:   string(codebox.HarnessPi),
		Runtime:   string(codebox.RuntimeMicrosandbox),
		Isolation: string(codebox.IsolationFull),
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
		Set: map[string]bool{
			"root": true, "harness": true, "runtime": true, "isolation": true,
			"providers": true, "skills": true, "mcp": true, "github": true,
		},
	}
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = initRun(opts, bufio.NewReader(strings.NewReader("")), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("initRun(--replace, Combined) failed: code=%d err=%v", code, err)
	}
	if !strings.Contains(out, "recréer") {
		t.Fatalf("concise combined --replace changing OpenCode -> Pi must inform user that sandbox will be recreated, got:\n%s", out)
	}
}

func TestInitOnExistingProjectConfirmsBeforeRunningWizard(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	initial := codebox.ProjectManifest{
		SchemaVersion: 8,
		Runtime:       string(codebox.RuntimeMicrosandbox),
		Isolation:     string(codebox.IsolationFull),
		Harness:       string(codebox.HarnessOpenCode),
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), initial); err != nil {
		t.Fatal(err)
	}
	origTTY, origStdoutTTY, origCombined, origConfirm := initTTYFn, initStdoutTTYFn, combinedFirstRunFn, confirmInitReplaceFn
	t.Cleanup(func() {
		initTTYFn, initStdoutTTYFn, combinedFirstRunFn, confirmInitReplaceFn = origTTY, origStdoutTTY, origCombined, origConfirm
	})
	initTTYFn = func() bool { return true }
	initStdoutTTYFn = func() bool { return true }

	t.Run("declining stops before screens and leaves manifest untouched", func(t *testing.T) {
		confirmCalls := 0
		confirmInitReplaceFn = func(string) (bool, error) {
			confirmCalls++
			return false, nil
		}
		combinedFirstRunFn = func(initOptions, *bufio.Reader) (int, error) {
			t.Fatal("declining replace must not launch the three-step first run")
			return 1, nil
		}
		var code int
		var err error
		out := captureStdout(t, func() {
			code, err = initCmd([]string{"--root", root})
		})
		if code != 0 || err != nil {
			t.Fatalf("declined initCmd = (%d, %v), want (0, nil)", code, err)
		}
		if confirmCalls != 1 {
			t.Fatalf("confirmCalls = %d, want 1", confirmCalls)
		}
		if !strings.Contains(out, "rien n'a été modifié") {
			t.Fatalf("expected cancellation notice, got %q", out)
		}
	})

	t.Run("aborting propagates error before screens", func(t *testing.T) {
		confirmInitReplaceFn = func(string) (bool, error) { return false, huh.ErrUserAborted }
		combinedFirstRunFn = func(initOptions, *bufio.Reader) (int, error) {
			t.Fatal("aborted replace confirm must not launch the three-step first run")
			return 1, nil
		}
		code, err := initCmd([]string{"--root", root})
		if code != 1 || !errors.Is(err, huh.ErrUserAborted) {
			t.Fatalf("aborted initCmd = (%d, %v), want (1, ErrUserAborted)", code, err)
		}
	})

	t.Run("confirming sets Replace=true so answers are saved", func(t *testing.T) {
		confirmCalls := 0
		confirmInitReplaceFn = func(string) (bool, error) {
			confirmCalls++
			return true, nil
		}
		var received initOptions
		combinedFirstRunFn = func(opts initOptions, _ *bufio.Reader) (int, error) {
			received = opts
			return 0, nil
		}
		code, err := initCmd([]string{"--root", root})
		if code != 0 || err != nil {
			t.Fatalf("confirmed initCmd = (%d, %v), want (0, nil)", code, err)
		}
		if confirmCalls != 1 {
			t.Fatalf("confirmCalls = %d, want 1", confirmCalls)
		}
		if !received.Replace {
			t.Fatal("confirmed initCmd must pass Replace=true to combinedFirstRunFn so answers are not dropped at the end")
		}
	})

	t.Run("explicit --replace skips upfront confirmation", func(t *testing.T) {
		confirmInitReplaceFn = func(string) (bool, error) {
			t.Fatal("--replace must not ask confirmation again")
			return false, nil
		}
		var received initOptions
		combinedFirstRunFn = func(opts initOptions, _ *bufio.Reader) (int, error) {
			received = opts
			return 0, nil
		}
		code, err := initCmd([]string{"--root", root, "--replace"})
		if code != 0 || err != nil {
			t.Fatalf("initCmd --replace = (%d, %v), want (0, nil)", code, err)
		}
		if !received.Replace {
			t.Fatal("initCmd --replace must preserve Replace=true")
		}
	})
}

// TestInitHelpNeedsNoTerminal pins that the help path is answered without a
// prompt, since it is the one thing a user reaches for when the questions are
// unclear.
func TestInitHelpNeedsNoTerminal(t *testing.T) {
	out := captureStdout(t, func() {
		if code, err := initCmd([]string{"--help"}); code != 0 || err != nil {
			t.Fatalf("init --help: code=%d err=%v", code, err)
		}
	})
	for _, want := range []string{"--root", "--isolation", "--replace", "Sans terminal",
		"[1/3] Provider et clé", "[2/3] Modèles", "[3/3] Skills"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the help must document %q: %q", want, out)
		}
	}
	// Expert flags stay documented, but only after the everyday ones (#767).
	advanced := strings.Index(out, "Options avancées")
	if advanced < 0 {
		t.Fatalf("the help must have an advanced block: %q", out)
	}
	for _, expert := range []string{"--cpus", "--memory-mb", "--isolation", "--credential-ref", "--runtime"} {
		if i := strings.Index(out, expert); i < advanced {
			t.Errorf("%q must appear only in the advanced block: %q", expert, out)
		}
	}
}

// TestIsTTYTreatsDevNullAsNonInteractive pins the script idiom: /dev/null is a
// character device, so a naive check calls it a terminal, and
// `init --yes < /dev/null` would then silently configure whatever directory
// the script happened to run from.
func TestIsTTYTreatsDevNullAsNonInteractive(t *testing.T) {
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Skipf("cannot open %s: %v", os.DevNull, err)
	}
	defer func() { _ = devNull.Close() }()
	orig := os.Stdin
	os.Stdin = devNull
	defer func() { os.Stdin = orig }()
	if isTTY() {
		t.Fatalf("%s must not be reported as a terminal", os.DevNull)
	}
}

// TestInitSkipsQuestionsAnsweredByFlags pins that the flag surface and the
// prompts are one coherent path: a supplied flag is not re-asked, and the
// displayed default is the value that will actually be used.
func TestInitSkipsQuestionsAnsweredByFlags(t *testing.T) {
	stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
	root := initTestProject(t)
	input := "\n\n" // harness default, then GitHub defaults to off
	out := captureStdout(t, func() {
		code, err := initRun(initOptions{
			Root: root, Runtime: "microsandbox", Isolation: "backend", Model: "albert/x",
			CPUs: 4, MemoryMB: 2048, CredentialRef: "work",
			Set: map[string]bool{"root": true, "runtime": true, "isolation": true, "model": true, "cpus": true, "memory-mb": true, "credential-ref": true, "skills": true, "skills-storage": true},
		}, bufio.NewReader(strings.NewReader(input)), true)
		if code != 0 || err != nil {
			t.Fatalf("initRun: code=%d err=%v", code, err)
		}
	})
	for _, asked := range []string{"racine :", "machine [", "isolation [", "modèle principal [", "processeurs [", "mémoire [", "Skills sélectionnées"} {
		if strings.Contains(out, asked) {
			t.Fatalf("a question already answered by a flag must not be asked (%q): %q", asked, out)
		}
	}
	if strings.Contains(out, "Appliquer ?") {
		t.Fatalf("no review screen may be shown (#333): %q", out)
	}
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	// The flag values are what got written: the prompt must not have been able
	// to override them, and no engine default may have leaked in.
	if pm.Isolation != "backend" || pm.CPUs != 4 || pm.MemoryMB != 2048 || pm.CredentialRef != "work" {
		t.Fatalf("manifest = %+v", pm)
	}
}

// TestInitLineEOFDoesNotApply pins that a closed input cancels the line
// wizard instead of applying defaults. Every other question is answered, so
// the harness prompt is the only one left: EOF there used to keep the default
// and reach the write, replacing an existing configuration under --replace
// without anyone re-confirming it (#333).
func TestInitLineEOFDoesNotApply(t *testing.T) {
	root := initTestProject(t)
	writeManifest(t, root, codebox.ProjectManifest{Runtime: "microsandbox", Isolation: "full", CPUs: 3, MemoryMB: 4096})
	before, err := os.ReadFile(codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	opts := initOptions{
		Root: root, Replace: true, Runtime: "microsandbox",
		Set: map[string]bool{"root": true, "runtime": true, "github": true, "skills": true, "skills-storage": true, "mcps": true},
	}
	code, err := initRun(opts, bufio.NewReader(strings.NewReader("")), true)
	if code == 0 || err == nil {
		t.Fatalf("EOF must cancel instead of applying: code=%d err=%v", code, err)
	}
	if !strings.Contains(err.Error(), "aucune réponse") {
		t.Fatalf("the cancellation must say nothing was written: %v", err)
	}
	after, readErr := os.ReadFile(codebox.ProjectManifestPath(root))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(before) != string(after) {
		t.Fatal("EOF must leave the existing configuration untouched")
	}
}

// TestInitValidatesFlagsBeforeAsking pins that a bad flag value is reported
// immediately: making someone answer six prompts to learn about a typo is a
// needless cost.
func TestInitValidatesFlagsBeforeAsking(t *testing.T) {
	root := initTestProject(t)
	for _, tc := range []struct {
		name string
		opts initOptions
		want string
	}{
		{"bad runtime", initOptions{Root: root, Runtime: "podman", Set: map[string]bool{"root": true, "runtime": true}}, "microsandbox"},
		{"bad isolation", initOptions{Root: root, Isolation: "sometimes", Set: map[string]bool{"root": true, "isolation": true}}, "isolation"},
		{"zero cpus", initOptions{Root: root, CPUs: 0, Set: map[string]bool{"root": true, "cpus": true}}, "--cpus doit être un entier de 1 à"},
		{"huge memory", initOptions{Root: root, MemoryMB: codebox.MaxSandboxMemoryMB + 1, Set: map[string]bool{"root": true, "memory-mb": true}}, "--memory-mb doit être un entier de 1 à"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			_ = captureStdout(t, func() {
				_, err = initRun(tc.opts, bufio.NewReader(strings.NewReader("")), true)
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestParseInitArgsRejectsAFlagAsValue pins that `--root --yes` is a missing
// value, not a directory named "--yes".
func TestParseInitArgsRejectsAFlagAsValue(t *testing.T) {
	_, err := parseInitArgs([]string{"--root", "--yes"})
	if err == nil || !strings.Contains(err.Error(), "exige une valeur") {
		t.Fatalf("error = %v, want a missing-value error", err)
	}
}

// TestParseInitArgsRejectsAdvanced pins that the withdrawn advanced-settings
// flag is now an unknown option (#657).
func TestParseInitArgsRejectsAdvanced(t *testing.T) {
	_, err := parseInitArgs([]string{`--advanced`})
	if err == nil || !strings.Contains(err.Error(), "option inconnue") {
		t.Fatalf("error = %v, want an unknown-option error", err)
	}
}

// TestInitStopsOnAModelTheCatalogueDoesNotList pins both halves of the model
// rule at the CLI level: a listing that does not contain the model stops the
// setup (the answer must change), while an unreachable catalogue only warns.
func TestInitStopsOnAModelTheCatalogueDoesNotList(t *testing.T) {
	root := initTestProject(t)
	stubCatalogueCheck(t, func(string, string) (string, error) {
		return "", fmt.Errorf("le modèle %q ne figure pas dans le catalogue Albert", "albert/gone")
	})
	var err error
	_ = captureStdout(t, func() {
		_, err = initRun(initOptions{Root: root, Model: "albert/gone", Yes: true, Set: map[string]bool{"root": true, "model": true}},
			bufio.NewReader(strings.NewReader("")), false)
	})
	if err == nil || !strings.Contains(err.Error(), "catalogue") {
		t.Fatalf("a model the catalogue does not list must stop the setup: %v", err)
	}
	if _, err := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(err) {
		t.Fatalf("a refused model must leave nothing on disk (stat err = %v)", err)
	}

	// Unreachable catalogue: a warning, and the setup proceeds.
	stubCatalogueCheck(t, func(string, string) (string, error) {
		return "le modèle a été enregistré sans vérification : le catalogue Albert est injoignable", nil
	})
	out := captureStdout(t, func() {
		code, err := initRun(initOptions{Root: root, Model: "albert/deepseek-v4-flash", Yes: true, Set: map[string]bool{"root": true, "model": true}},
			bufio.NewReader(strings.NewReader("")), false)
		if code != 0 || err != nil {
			t.Fatalf("initRun: code=%d err=%v", code, err)
		}
	})
	if !strings.Contains(out, "sans vérification") {
		t.Fatalf("the warning must reach the user: %q", out)
	}
}

// TestInitRejectsATypedZero pins that an explicit 0 is out of range, not
// "use the default" (#170): the flag is the only way left to set resources.
func TestInitRejectsATypedZero(t *testing.T) {
	for flag, opts := range map[string]initOptions{
		"--cpus":      {Set: map[string]bool{"cpus": true}},
		"--memory-mb": {Set: map[string]bool{"memory-mb": true}},
	} {
		if err := validateInitOptions(opts); err == nil || !strings.Contains(err.Error(), flag) {
			t.Errorf("%s 0 must be rejected naming the flag, got %v", flag, err)
		}
	}
}

// TestOfferProjectInitSkipsWhenConfigured pins the first rule: a project that
// already has a configuration is never asked about it, so a normal launch
// takes no new step.
func TestOfferProjectInitSkipsWhenConfigured(t *testing.T) {
	root := initTestProject(t)
	if _, err := (codebox.InitWizard{}).Plan(codebox.InitAnswers{Root: root}); err != nil {
		t.Fatal(err)
	}
	if code, err := initRun(initOptions{Root: root, Yes: true, Set: map[string]bool{"root": true}},
		bufio.NewReader(strings.NewReader("")), false); err != nil || code != 0 {
		t.Fatalf("precondition: init must write a manifest: code=%d err=%v", code, err)
	}
	configured, code, err := offerProjectInit(root, parsedArgs{action: "attach"})
	if !configured || code != 0 || err != nil {
		t.Fatalf("a configured project must proceed: configured=%v code=%d err=%v", configured, code, err)
	}
}

func clearLaunchChoiceEnv(t *testing.T) {
	t.Helper()
	// The launch offer correctly treats exported runtime choices as supplied
	// answers. These tests exercise the no-env path, so isolate them from a
	// developer shell that may export RUNTIME or ISOLATION.
	t.Setenv("RUNTIME", "")
	t.Setenv("ISOLATION", "")
}

// TestOfferProjectInitWithNoTerminalNamesTheCommand pins the non-TTY contract
// on the launch path: nothing waits, and the failure says exactly what to run.
func TestOfferProjectInitWithNoTerminalNamesTheCommand(t *testing.T) {
	clearLaunchChoiceEnv(t)
	root := initTestProject(t)
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Skipf("cannot open %s: %v", os.DevNull, err)
	}
	defer func() { _ = devNull.Close() }()
	orig := os.Stdin
	os.Stdin = devNull
	defer func() { os.Stdin = orig }()

	configured, code, err := offerProjectInit(root, parsedArgs{action: "attach"})
	if configured {
		t.Fatal("an unconfigured project must not proceed silently without a terminal")
	}
	if code != 1 || err == nil {
		t.Fatalf("code=%d err=%v", code, err)
	}
	for _, want := range []string{"--root", "--yes", codebox.ProjectManifestPath(root)} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the failure must mention %q: %v", want, err)
		}
	}
	if _, err := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(err) {
		t.Fatalf("nothing may be written without an answer (stat err = %v)", err)
	}
}

// TestOfferProjectInitRespectsExplicitChoices pins that a launch already
// carrying its own runtime or isolation flags is not asked to configure a
// project: those flags are the answer the offer would collect.
func TestOfferProjectInitRespectsExplicitChoices(t *testing.T) {
	clearLaunchChoiceEnv(t)
	root := initTestProject(t)
	for _, parsed := range []parsedArgs{{action: "start", runtime: "--agent-vm"}, {action: "start", isolation: "backend"}} {
		configured, _, err := offerProjectInit(root, parsed)
		if !configured || err != nil {
			t.Fatalf("an explicit choice must skip the offer: configured=%v err=%v", configured, err)
		}
	}
}

// TestOfferProjectInitAppliesWhatItWrote pins that accepting the offer is not
// cosmetic: the manifest written by the offer is what the launch then applies.
func TestOfferProjectInitAppliesWhatItWrote(t *testing.T) {
	clearLaunchChoiceEnv(t)
	stubCombinedFirstRunLegacy(t)
	stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
	stubProjectSkills(t)
	root := initTestProject(t)
	// harness, VM, skills, no-skill confirmation, storage, MCPs, GitHub.
	// The offer no longer adds separate confirmation and intro prompts (#461).
	input := "\n\n\ny\n\n\n"
	devNullLike := bufio.NewReader(strings.NewReader(input))

	// Drive the offer with the same answers a user would give.
	var configured bool
	var err error
	_ = captureStdout(t, func() {
		configured, _, err = offerProjectInitWithReader(root, parsedArgs{action: "attach"}, devNullLike, true)
	})
	if err != nil || !configured {
		t.Fatalf("the offer must go through: configured=%v err=%v", configured, err)
	}
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatalf("the offer must write the manifest: %v", err)
	}
	if len(pm.MCPConnectors) != 0 {
		t.Fatalf("MCP connectors = %v, want none for a fresh project", pm.MCPConnectors)
	}
	runtimeChoice, isolationChoice := projectRuntimeIsolation(root)
	if runtimeChoice != codebox.RuntimeMicrosandbox || isolationChoice != codebox.IsolationFull {
		t.Fatalf("the launch must resolve what the offer wrote: %q / %q", runtimeChoice, isolationChoice)
	}
}

// TestOfferProjectInitSkipsWhenTheEnvironmentDecides pins that a choice made
// through the documented environment variables counts as an answer: a CI run
// exporting RUNTIME or ISOLATION has no terminal to be asked with, and asking
// anyway would turn a working launch into a failure.
func TestOfferProjectInitSkipsWhenTheEnvironmentDecides(t *testing.T) {
	for _, env := range []string{"RUNTIME", "ISOLATION"} {
		t.Run(env, func(t *testing.T) {
			root := initTestProject(t)
			t.Setenv(env, "microsandbox")
			if env == "ISOLATION" {
				t.Setenv(env, "backend")
			}
			devNull, err := os.Open(os.DevNull)
			if err != nil {
				t.Skipf("cannot open %s: %v", os.DevNull, err)
			}
			defer func() { _ = devNull.Close() }()
			orig := os.Stdin
			os.Stdin = devNull
			defer func() { os.Stdin = orig }()

			configured, code, err := offerProjectInit(root, parsedArgs{action: "start"})
			if !configured || code != 0 || err != nil {
				t.Fatalf("an environment-carried choice must skip the offer: configured=%v code=%d err=%v", configured, code, err)
			}
		})
	}
	// An empty exported value selects nothing, so it is not a choice.
	root := initTestProject(t)
	t.Setenv("RUNTIME", "")
	t.Setenv("ISOLATION", "")
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Skipf("cannot open %s: %v", os.DevNull, err)
	}
	defer func() { _ = devNull.Close() }()
	orig := os.Stdin
	os.Stdin = devNull
	defer func() { os.Stdin = orig }()
	if configured, _, _ := offerProjectInit(root, parsedArgs{action: "start"}); configured {
		t.Fatal("an empty exported value must not silently stand in for a configuration")
	}
}

// TestOfferProjectInitWarnsOnABrokenManifest pins that a manifest the launch
// cannot read is not passed over in silence: the launch readers tolerate the
// error, so this is the only place holding it.
func TestOfferProjectInitWarnsOnABrokenManifest(t *testing.T) {
	root := initTestProject(t)
	if err := os.MkdirAll(filepath.Dir(codebox.ProjectManifestPath(root)), 0o755); err != nil {
		t.Fatal(err)
	}
	// A secret-looking field is rejected by the reader, like a broken one.
	if err := os.WriteFile(codebox.ProjectManifestPath(root), []byte(`{"schemaVersion":1,"apiKey":"leak"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var configured bool
	var err error
	stderr := captureStderr(t, func() {
		configured, _, err = offerProjectInit(root, parsedArgs{action: "attach"})
	})
	if err != nil || !configured {
		t.Fatalf("a broken manifest must not block the launch: configured=%v err=%v", configured, err)
	}
	if !strings.Contains(stderr, "est illisible") || !strings.Contains(stderr, "--replace") {
		t.Fatalf("the user must be told the manifest is ignored and how to fix it: %q", stderr)
	}
	// And the broken file is left alone: the offer must not replace it.
	raw, readErr := os.ReadFile(codebox.ProjectManifestPath(root))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !strings.Contains(string(raw), "leak") {
		t.Fatalf("the offer must not rewrite the manifest: %s", raw)
	}
}

// TestIsLaunchActionPinsTheGuestBuildingSet keeps the one action set the launch
// flow shares from drifting: the offer, the malformed-config gate and the guest
// sizing gate all key off it, and a read-only action must never be gated on a
// configuration the user may have come to inspect because it is broken.
func TestIsLaunchActionPinsTheGuestBuildingSet(t *testing.T) {
	for _, action := range []string{"attach", "start", "restart", "recreate"} {
		if !isLaunchAction(action) {
			t.Fatalf("%q builds a guest and must be a launch action", action)
		}
	}
	for _, action := range []string{"stop", "logs", "shell", "check", "doctor", "clean", "help", "version", "config", "auth", "bindings", "workspace", "init", "trust", "models"} {
		if isLaunchAction(action) {
			t.Fatalf("%q does not build a guest and must not be gated on the project configuration", action)
		}
	}
}

// TestGitHubRightsMessagesAreDistinct pins the #169 case-4 criterion that the
// four failure causes are told apart on screen, in plain French, and that no
// internal term leaks into any of them.
func TestGitHubRightsMessagesAreDistinct(t *testing.T) {
	remote := codebox.GitHubRemote{URL: "https://github.com/etalab-ia/mon-projet.git", Repo: "etalab-ia/mon-projet"}
	cases := []struct {
		rights codebox.GitHubRepoRights
		want   string
	}{
		{codebox.GitHubRepoRightsNoAccess, "Votre token n'a pas accès à etalab-ia/mon-projet. Ajoutez ce repo au token sur GitHub."},
		{codebox.GitHubRepoRightsInsufficient, "Votre token n'a pas les droits nécessaires. Il lui faut Contents et Pull requests en lecture et écriture."},
		{codebox.GitHubRepoRightsOrgPending, "L'organisation etalab-ia n'a pas encore approuvé votre token."},
		{codebox.GitHubRepoRightsInvalid, "Votre token n'est plus accepté par GitHub."},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		got := gitHubRightsMessage(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true, HasToken: true, Rights: tc.rights})
		if !strings.Contains(got, tc.want) {
			t.Fatalf("rights %v message = %q, want it to contain %q", tc.rights, got, tc.want)
		}
		if seen[got] {
			t.Fatalf("rights %v shares its message with another cause: %q", tc.rights, got)
		}
		seen[got] = true
	}
}

// TestGitHubScreensAvoidInternalTerms pins the #169 criterion that no internal
// term appears in any of the four screens or their transcript. The terms are
// the ones the epic names: the guest, a grant, the secret proxy, a binding, and
// the workflow nickname the earlier screens used.
func TestGitHubScreensAvoidInternalTerms(t *testing.T) {
	remote := codebox.GitHubRemote{URL: "https://github.com/etalab-ia/mon-projet.git", Repo: "etalab-ia/mon-projet"}
	screens := []string{
		gitHubApprovedScreen(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true, HasToken: true, Login: "kaaloo", Rights: codebox.GitHubRepoRightsOK}, "[5/5] GitHub (facultatif)"),
		gitHubNoOriginScreen("[5/5] GitHub (facultatif)"),
		gitHubNoTokenScreen(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true}, "[5/5] GitHub (facultatif)"),
		gitHubInsufficientScreen(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true, HasToken: true, Rights: codebox.GitHubRepoRightsOrgPending}, "[5/5] GitHub (facultatif)"),
		gitHubStoreErrorScreen(errors.New("secret-service locked"), "[5/5] GitHub (facultatif)"),
		gitHubRuntimeScreen(codebox.RuntimeAgentVM, "[5/5] GitHub (facultatif)"),
	}
	// The failure surfaces reach the user too, so they are held to the same
	// register as the screens themselves.
	for _, rights := range []codebox.GitHubRepoRights{
		codebox.GitHubRepoRightsNoAccess, codebox.GitHubRepoRightsInsufficient,
		codebox.GitHubRepoRightsOrgPending, codebox.GitHubRepoRightsSSO,
		codebox.GitHubRepoRightsInvalid, codebox.GitHubRepoRightsUnknown,
	} {
		screens = append(screens, gitHubRightsMessage(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true, HasToken: true, Rights: rights}))
	}
	forbidden := []string{"guest", "grant", "granted", "secret proxy", "binding", "workflow", "P09", "P22", "token approval"}
	for _, screen := range screens {
		lower := strings.ToLower(screen)
		for _, term := range forbidden {
			if strings.Contains(lower, strings.ToLower(term)) {
				t.Fatalf("screen uses the internal term %q:\n%s", term, screen)
			}
		}
	}
}

// TestInitRendersGitHubStepAfterSkills pins the on-screen step order:
// the GitHub screen must not be printed before skills (#645 removed MCP). A displayed
// root does not suppress the beginner counters (#312).
func TestInitRendersGitHubStepAfterSkills(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	stubWizardHuh(t)
	input := strings.Join([]string{"", "", "", "", "", "", "", "", "", "", "", ""}, "\n") + "\n"
	var (
		code int
		err  error
	)
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("initRun: code=%d err=%v out=\n%s", code, err, out)
	}
	skillsAt := strings.Index(out, "Skills (facultatif)")
	githubAt := strings.Index(out, "[5/5] GitHub (facultatif)")
	if skillsAt < 0 || githubAt < 0 {
		t.Fatalf("both step screens must be rendered (skills %d, GitHub %d):\n%s", skillsAt, githubAt, out)
	}
	if skillsAt >= githubAt {
		t.Fatalf("step order must be skills then GitHub, got skills %d, GitHub %d", skillsAt, githubAt)
	}
	if strings.Contains(out, "MCP (facultatif)") {
		t.Fatalf("the MCP screen must not be rendered: %s", out)
	}
}

// TestGitHubApprovedScreenWithoutLogin pins the fallback when GitHub reports a
// valid token but no login: the screen must still read as a completed check,
// never as "compte ," with an empty name.
func TestGitHubApprovedScreenWithoutLogin(t *testing.T) {
	remote := codebox.GitHubRemote{URL: "https://github.com/etalab-ia/mon-projet.git", Repo: "etalab-ia/mon-projet"}
	screen := gitHubApprovedScreen(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true, HasToken: true, Login: "", Rights: codebox.GitHubRepoRightsOK}, "[5/5] GitHub (facultatif)")
	if strings.Contains(screen, "compte ,") || strings.Contains(screen, "compte  ,") {
		t.Fatalf("an unknown login must not render an empty account name:\n%s", screen)
	}
	if !strings.Contains(screen, "droits vérifiés sur ce repo ✅") {
		t.Fatalf("the verified check must still be stated:\n%s", screen)
	}
}

// TestInitReopensQuestionsWhenGitHubChangesBeforeWriting pins #155 for the
// interactive path: if the GitHub situation changes between the answer and the
// write (a token revoked meanwhile), the run reopens the questions with the
// answers intact instead of failing after the last screen. Only a
// non-interactive run fails outright, because it has nobody to re-ask.
func TestInitReopensQuestionsWhenGitHubChangesBeforeWriting(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalHostResources := detectHostResourcesFn
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	t.Cleanup(func() { detectHostResourcesFn = originalHostResources })
	originalProbe, originalApprove := githubInitProbeFn, approveGitHubForProjectFn
	probes := 0
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		probes++
		// The step's own probes (there is one per screen) approve; the
		// pre-write re-check finds the token no longer usable.
		if probes == 1 {
			return codebox.GitHubProjectStatus{
				Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
				HasOrigin: true,
				HasToken:  true,
				Login:     "kai",
				Rights:    codebox.GitHubRepoRightsOK,
			}
		}
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "kai",
			Rights:    codebox.GitHubRepoRightsInvalid,
		}
	}
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { githubInitProbeFn, approveGitHubForProjectFn = originalProbe, originalApprove })

	// First pass: harness, VM, skills, no-skill confirmation, storage, MCPs,
	// then Yes to GitHub. The pre-write re-check then finds it unusable, so the
	// questions reopen (harness and VM included) and the second pass continues
	// without GitHub.
	input := strings.Join([]string{
		"", "", "", "y", "", "o",
		"", "", "", "y", "", "c",
	}, "\n") + "\n"
	var (
		code int
		err  error
	)
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if !strings.Contains(out, "La situation GitHub a changé depuis votre réponse") {
		t.Fatalf("the changed situation must be explained and the questions reopened:\n%s", out)
	}
	if code != 0 || err != nil {
		t.Fatalf("a reopened run must still finish: code=%d err=%v out=\n%s", code, err, out)
	}
	if approved {
		t.Fatal("no approval may be recorded when the re-check never approved")
	}
}

// TestInitGitHubStepExplainsUnsupportedRuntime pins the #155 class of failure on
// the runtime axis: the GitHub workflow needs Microsandbox, so choosing
// agent-vm and then approving it used to fail only at the end, discarding every
// answer. The step now states the limitation on its own screen and the run
// completes without an approval.
func TestInitGitHubStepExplainsUnsupportedRuntime(t *testing.T) {
	const runtimeName = "agent-vm"
	root := initTestProject(t)
	stubProjectSkills(t)
	originalApprove := approveGitHubForProjectFn
	approved := false
	approveGitHubForProjectFn = func(string) error { approved = true; return nil }
	t.Cleanup(func() { approveGitHubForProjectFn = originalApprove })

	// Skills, no-skill confirmation, storage, MCPs, GitHub, apply.
	input := strings.Join([]string{"", "", "", "", "", ""}, "\n") + "\n"
	opts := initOptions{
		Root: root, Runtime: runtimeName, Replace: true,
		Set: map[string]bool{"root": true, "runtime": true},
	}
	var (
		code int
		err  error
	)
	out := captureStdout(t, func() {
		code, err = initRun(opts, bufio.NewReader(strings.NewReader(input)), true)
	})
	// agent-vm is macOS/Linux only, so on Windows the run is refused before
	// the GitHub step for an unrelated reason. Asserting here would
	// only pin that gate, not this screen.
	if runtime.GOOS == "windows" {
		return
	}
	if code != 0 || err != nil {
		t.Fatalf("choosing %s then continuing must complete the run: code=%d err=%v out=\n%s", runtimeName, code, err, out)
	}
	if !strings.Contains(out, "n'est pas disponible avec "+runtimeName) {
		t.Fatalf("the screen must name the runtime limitation:\n%s", out)
	}
	if approved {
		t.Fatal("no approval may be recorded for a runtime that cannot support it")
	}
	if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); statErr != nil {
		t.Fatalf("the project must still be configured: %v", statErr)
	}
}

// TestInitGitHubFlagFailsInsteadOfReopening pins the --github escape hatch: with
// the flag set the GitHub step never runs, so reopening the questions on a
// failed re-check would re-ask everything and block again, forever. The flag
// path must fail once with the cause named.
func TestInitGitHubFlagFailsInsteadOfReopening(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalProbe := githubInitProbeFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Login:     "kai",
			Rights:    codebox.GitHubRepoRightsInvalid,
		}
	}
	t.Cleanup(func() { githubInitProbeFn = originalProbe })

	input := strings.Repeat("\n", 20)
	var (
		code int
		err  error
	)
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, GitHub: true, Set: map[string]bool{"root": true, "github": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code == 0 || err == nil {
		t.Fatalf("--github with unusable rights must fail: code=%d err=%v\n%s", code, err, out)
	}
	if strings.Count(out, "Réouverture des questions") > 0 {
		t.Fatalf("--github must not reopen the questions: it would loop forever\n%s", out)
	}
	if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); statErr == nil {
		t.Fatal("nothing may be written when the re-check blocks")
	}
}

// TestInitLockedStoreOffersContinuingWithoutGitHub pins that an unreadable
// credential store is a screen with a way out, not an abort: GitHub is
// optional, so a locked keychain must not cost every other answer.
func TestInitLockedStoreOffersContinuingWithoutGitHub(t *testing.T) {
	root := initTestProject(t)
	stubProjectSkills(t)
	originalProbe := githubInitProbeFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		return codebox.GitHubProjectStatus{
			Remote:     codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin:  true,
			TokenError: errors.New("secret-service locked"),
		}
	}
	t.Cleanup(func() { githubInitProbeFn = originalProbe })

	// Eleven blank answers reach the GitHub screen; Enter continues without it.
	input := strings.Repeat("\n", 14)
	var (
		code int
		err  error
	)
	out := captureStdout(t, func() {
		code, err = initRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(input)), true)
	})
	if code != 0 || err != nil {
		t.Fatalf("a locked store must not abort the run: code=%d err=%v\n%s", code, err, out)
	}
	// The sentence wraps across two lines in the rendered screen, so match a
	// phrase that stays on one line.
	if !strings.Contains(out, "verrouillé") || !strings.Contains(out, "Continuer sans GitHub") {
		t.Fatalf("the store screen must explain the lock and offer a way out:\n%s", out)
	}
	if strings.Contains(out, "Aucun jeton GitHub n'est enregistré") {
		t.Fatalf("a locked store must not be reported as a missing token:\n%s", out)
	}
	if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); statErr != nil {
		t.Fatalf("the project must still be configured: %v", statErr)
	}
}

// TestGitHubAccountLabelAlwaysNamesSomething pins the shared label: an accepted
// token with no reported login must still read as a completed check in both
// UIs, never as "compte ,".
func TestGitHubAccountLabelAlwaysNamesSomething(t *testing.T) {
	withLogin := codebox.GitHubProjectStatus{Login: "kai"}
	if got := gitHubAccountLabel(withLogin); got != "compte kai" {
		t.Fatalf("label with login = %q", got)
	}
	withoutLogin := codebox.GitHubProjectStatus{}
	if got := gitHubAccountLabel(withoutLogin); got != "token accepté" {
		t.Fatalf("label without login = %q", got)
	}
	if strings.Contains(gitHubAccountLabel(withoutLogin), "compte") {
		t.Fatal("an unknown login must not render an empty account name")
	}
}

// TestGitHubRightsMessageCoversEveryCause pins that each rights verdict has its
// own sentence and its own remedy: a throttled probe must not tell the user to
// change a token, and SSO must not tell them to wait for an approval.
func TestGitHubRightsMessageCoversEveryCause(t *testing.T) {
	remote := codebox.GitHubRemote{URL: "https://github.com/etalab-ia/mon-projet.git", Repo: "etalab-ia/mon-projet"}
	cases := map[codebox.GitHubRepoRights][]string{
		codebox.GitHubRepoRightsNoAccess:     {"accès"},
		codebox.GitHubRepoRightsInsufficient: {"Contents", "Pull requests"},
		codebox.GitHubRepoRightsOrgPending:   {"n'a pas encore approuvé"},
		codebox.GitHubRepoRightsSSO:          {"Single sign-on"},
		codebox.GitHubRepoRightsInvalid:      {"n'est plus accepté"},
		codebox.GitHubRepoRightsUnknown:      {"réseau"},
	}
	seen := make(map[string]codebox.GitHubRepoRights, len(cases))
	for rights, wants := range cases {
		msg := gitHubRightsMessage(codebox.GitHubProjectStatus{Remote: remote, HasOrigin: true, HasToken: true, Rights: rights})
		for _, want := range wants {
			if !strings.Contains(msg, want) {
				t.Fatalf("rights %d message %q must mention %q", rights, msg, want)
			}
		}
		if prev, dup := seen[msg]; dup {
			t.Fatalf("rights %d and %d share a message: %q", prev, rights, msg)
		}
		seen[msg] = rights
	}
}

// TestInitIntroOmitsLegacyRuntimes: the default intro presents Microsandbox
// only, and no longer points at the removed advanced settings (#312, #657).
func TestInitIntroOmitsLegacyRuntimes(t *testing.T) {
	out := captureStdout(t, func() {
		if !printInitIntro(t.TempDir(), bufio.NewReader(strings.NewReader("\n"))) {
			t.Fatal("the intro must accept Enter")
		}
	})
	for _, unwanted := range []string{"Tart", "agent-vm"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("the default intro must not name %s:\n%s", unwanted, out)
		}
	}
	if strings.Contains(out, "réglages avancés") {
		t.Errorf("the intro must not point at the removed advanced settings (#657):\n%s", out)
	}
	if !strings.Contains(out, ".env") {
		t.Errorf("the .env filtering note must stay in the intro:\n%s", out)
	}
}

// TestInitStepPrefixCounters pins the counter rule (#312, renumbered to five
// steps by #333): the beginner path numbers the steps, and any flag-provided
// expert setting hides the numbers instead of showing a misleading one.
func TestInitStepPrefixCounters(t *testing.T) {
	assertBeginner := func(name string, opts initOptions) {
		t.Helper()
		if got := initHarnessStepTitle(opts); got != "[1/5] Agent" {
			t.Errorf("%s: harness title = %q", name, got)
		}
		if got := initVMStepTitle(opts); got != "[2/5] Sandbox" {
			t.Errorf("%s: VM title = %q", name, got)
		}
		if got := initSkillsStepTitle(opts); got != "[3/5] " {
			t.Errorf("%s: skills prefix = %q", name, got)
		}
		if got := initGitHubStepTitle(opts); got != "[5/5] GitHub (facultatif)" {
			t.Errorf("%s: GitHub title = %q", name, got)
		}
	}
	assertBeginner("no options", initOptions{Set: map[string]bool{}})
	displayed := initOptionsWithDisplayedRoot(initOptions{Set: map[string]bool{}})
	if !displayed.Set["root"] {
		t.Fatal("the displayed root must still be recorded in the options")
	}
	assertBeginner("displayed root", displayed)
	assertBeginner("explicit root", initOptions{Set: map[string]bool{"root": true}})
	if got := initSkillsStepTitle(initOptions{Combined: true, Set: map[string]bool{}}); got != "[3/3] " {
		t.Errorf("combined skills prefix = %q, want [3/3] ", got)
	}
	for _, field := range []string{"runtime", "github", "model", "skills", "mcps"} {
		expert := initOptions{Set: map[string]bool{field: true}}
		if got := initSkillsStepTitle(expert); got != "" {
			t.Errorf("with --%s, skills prefix = %q, want no counter", field, got)
		}
		if got := initGitHubStepTitle(expert); got != "GitHub (facultatif)" {
			t.Errorf("with --%s, GitHub title = %q, want no counter", field, got)
		}
	}
}

// Rerunning init on a configured project must preserve its agent unless the
// user says otherwise: a non-interactive `init --replace --yes` used to write
// OpenCode back over a Pi project, because the harness was the one project
// setting the wizard never reseeded from the manifest.
func TestSeedInitAnswersFromManifestKeepsTheHarness(t *testing.T) {
	root := initTestProject(t)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		Runtime: "microsandbox", Isolation: "full", Model: "albert/qwen3-coder", Harness: "pi",
	}); err != nil {
		t.Fatal(err)
	}

	seeded := seedInitAnswersFromManifest(initOptions{Root: root}, codebox.InitAnswers{Root: root})
	if seeded.Harness != "pi" {
		t.Fatalf("seeded harness = %q, want the manifest's pi", seeded.Harness)
	}
	if seeded.Model != "albert/qwen3-coder" || seeded.Isolation != "full" {
		t.Fatalf("the rest of the manifest must still be seeded: %+v", seeded)
	}

	// An explicit --harness is the user's answer and must win. The flag
	// reaches the answers before seeding, so that is what the answers carry.
	flagged := seedInitAnswersFromManifest(
		initOptions{Root: root, Harness: "opencode", Set: map[string]bool{"harness": true}},
		codebox.InitAnswers{Root: root, Harness: "opencode"})
	if flagged.Harness != "opencode" {
		t.Fatalf("an explicit --harness was overwritten by the manifest: %q", flagged.Harness)
	}

	// A root without a manifest leaves the answer empty, so the wizard asks
	// rather than inheriting the previous project's agent.
	other := initTestProject(t)
	empty := seedInitAnswersFromManifest(initOptions{}, codebox.InitAnswers{Root: other, Harness: "pi"})
	if empty.Harness != "" {
		t.Fatalf("a project change carried the previous harness over: %q", empty.Harness)
	}
}

type stubInitGitHubStore struct {
	kind   string
	stored map[codebox.CredentialKind]string
}

func (s *stubInitGitHubStore) Kind() string                 { return s.kind }
func (s *stubInitGitHubStore) Verify(context.Context) error { return nil }
func (s *stubInitGitHubStore) Put(_ context.Context, kind codebox.CredentialKind, value string) error {
	if s.stored == nil {
		s.stored = map[codebox.CredentialKind]string{}
	}
	s.stored[kind] = value
	return nil
}

// TestInitGitHubAddWizardStoresWithoutEmptyStateDirOrJournal pins #509: adding
// a GitHub token inside `codebox init` must populate StateDir (avoiding
// `mkdir : no such file or directory`), record the credential store in StateDir
// rather than CWD, and skip writing setup-journal.json so standalone init never
// reopens setup on the next launch.
func TestInitGitHubAddWizardStoresWithoutEmptyStateDirOrJournal(t *testing.T) {
	stateDir := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Chdir(cwd)

	w := initGitHubAddWizard()
	if w.StateDir == "" {
		t.Fatal("initGitHubAddWizard left StateDir empty")
	}
	if !w.SkipJournal {
		t.Fatal("initGitHubAddWizard must set SkipJournal")
	}
	store := &stubInitGitHubStore{kind: "keychain"}
	w.Store = func(context.Context) (codebox.SetupStore, error) { return store, nil }

	if err := w.PutCredential(context.Background(), codebox.CredentialGithub, "github_pat_test_value"); err != nil {
		t.Fatalf("PutCredential failed: %v", err)
	}
	if store.stored[codebox.CredentialGithub] != "github_pat_test_value" {
		t.Fatalf("token was not stored: %+v", store.stored)
	}
	if got := codebox.RecordedCredentialStoreForKind(w.StateDir, codebox.CredentialGithub); got != "keychain" {
		t.Fatalf("recorded store = %q, want keychain", got)
	}
	if _, err := os.Stat(filepath.Join(w.StateDir, "setup-journal.json")); !os.IsNotExist(err) {
		t.Fatalf("standalone init GitHub token add must not create setup-journal.json: err=%v", err)
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("PutCredential created stray files in CWD: %v", entries)
	}
}

func TestGitHubTokenLoopAcceptsTokenAndLegacyWording(t *testing.T) {
	for _, input := range []string{"ajouter un token maintenant\n", "ajouter un jeton maintenant\n", "a\n"} {
		addNow, err := gitHubTokenLoop(bufio.NewReader(strings.NewReader(input)))
		if err != nil || !addNow {
			t.Fatalf("gitHubTokenLoop(%q) = (%v, %v), want (true, nil)", input, addNow, err)
		}
	}
	addNow, err := gitHubTokenLoop(bufio.NewReader(strings.NewReader("plus tard\n")))
	if err != nil || addNow {
		t.Fatalf("gitHubTokenLoop(\"plus tard\") = (%v, %v), want (false, nil)", addNow, err)
	}
}

func TestInteractiveInitPrintsNoRecap(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	origRun := huhRun
	origHost := detectHostResourcesFn
	origGitHub := githubInitProbeFn
	origCatalogue := catalogueModelWarningFn
	origSkills := projectSkillCatalogueFn
	origHuh := wizardHuhFn
	t.Cleanup(func() {
		huhRun = origRun
		detectHostResourcesFn = origHost
		githubInitProbeFn = origGitHub
		catalogueModelWarningFn = origCatalogue
		projectSkillCatalogueFn = origSkills
		wizardHuhFn = origHuh
	})
	wizardHuhFn = func() bool { return true }
	huhRun = func(*huh.Form) error { return nil }
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
	catalogueModelWarningFn = func(string, string) (string, error) { return "avertissement de test", nil }
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) { return nil, nil }

	opts := initOptions{
		Root:      root,
		Combined:  true,
		Model:     "albert/deepseek-v4-flash",
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
		Set:       map[string]bool{"root": true, "providers": true, "model": true},
	}
	var code int
	var err error
	var stderr string
	stdout := captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			code, err = initRun(opts, bufio.NewReader(strings.NewReader("")), true)
		})
	})
	if err != nil || code != 0 {
		t.Fatalf("interactive initRun = %d, %v", code, err)
	}
	if _, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root)); err != nil {
		t.Fatalf("manifest not written: %v", err)
	}
	if strings.Contains(stdout, "Récapitulatif du projet") {
		t.Errorf("interactive init must print no recap, got:\n%s", stdout)
	}
	if !strings.Contains(stderr, "Attention : avertissement de test") {
		t.Errorf("interactive init must print warnings on stderr, got stderr=%q", stderr)
	}
	if !strings.Contains(stdout, "Projet configuré.") {
		t.Errorf("interactive init missing trailer, got:\n%s", stdout)
	}
}

func TestParseInitArgsEqualsForm(t *testing.T) {
	opts, err := parseInitArgs([]string{"--harness=pi", "--runtime=agent-vm", "--yes"})
	if err != nil {
		t.Fatalf("parseInitArgs: %v", err)
	}
	if opts.Harness != "pi" || opts.Runtime != "agent-vm" || !opts.Set["harness"] || !opts.Set["runtime"] || !opts.Yes {
		t.Fatalf("options = %+v", opts)
	}
	for _, args := range [][]string{{"--harness=claude"}, {"--harness="}, {"--runtime="}, {"--yes=foo"}, {"--root=x"}} {
		if _, err := parseInitArgs(args); err == nil {
			t.Fatalf("%v must be rejected", args)
		}
	}
}

// TestOfferProjectInitReusesPreviousSetup pins #664: on a machine whose setup
// is complete, a new project is offered the previous configuration in one
// question; yes writes the manifest with the remembered skills.
func TestOfferProjectInitReusesPreviousSetup(t *testing.T) {
	type result struct {
		root, title, description    string
		asked, combined, configured bool
	}
	run := func(t *testing.T, completed, answer bool, lastSkills []string) result {
		t.Helper()
		clearLaunchChoiceEnv(t)
		setupTestEnv(t)
		var r result
		r.root = initTestProject(t) // seals reusePreviousSetupFn; overridden below
		stubInitSkillResolver(t)
		stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
		settingsPath, err := codebox.UserSettingsPath()
		if err != nil {
			t.Fatal(err)
		}
		if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
			Providers:    []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
			DefaultModel: "albert/deepseek-v4-flash",
			LastSkills:   lastSkills,
		}); err != nil {
			t.Fatal(err)
		}
		origCompleted, origReuse, origCombined := setupCompletedFn, reusePreviousSetupFn, combinedFirstRunFn
		t.Cleanup(func() {
			setupCompletedFn, reusePreviousSetupFn, combinedFirstRunFn = origCompleted, origReuse, origCombined
		})
		setupCompletedFn = func() (bool, error) { return completed, nil }
		reusePreviousSetupFn = func(title, description string) (bool, error) {
			r.asked, r.title, r.description = true, title, description
			return answer, nil
		}
		combinedFirstRunFn = func(initOptions, *bufio.Reader) (int, error) {
			r.combined = true
			return 0, nil
		}
		captureStdout(t, func() {
			r.configured, _, err = offerProjectInitWithReader(r.root, parsedArgs{action: "attach"},
				bufio.NewReader(strings.NewReader("")), true)
		})
		if err != nil {
			t.Fatalf("offer: %v", err)
		}
		return r
	}

	t.Run("yes", func(t *testing.T) {
		skills := []string{"official/securite-developpement", "official/rgaa"}
		r := run(t, true, true, skills)
		if !r.asked || r.combined || !r.configured {
			t.Fatalf("asked=%v combined=%v configured=%v; want the question, no first run, configured", r.asked, r.combined, r.configured)
		}
		// #771: the title and labels say the platforms are this machine's
		// and the skills only the last project's.
		if r.title != "Reprendre la configuration de ce poste ?" {
			t.Fatalf("title = %q", r.title)
		}
		for _, want := range []string{"Plateformes connues sur ce poste : Albert API", "Skills du dernier projet : " + strings.Join(skills, ", ")} {
			if !strings.Contains(r.description, want) {
				t.Fatalf("description %q must contain %q", r.description, want)
			}
		}
		pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(r.root))
		if err != nil || !equalStringSlices(pm.Skills, skills) {
			t.Fatalf("manifest skills = %v, err = %v; want %v", pm.Skills, err, skills)
		}
	})
	t.Run("no", func(t *testing.T) {
		r := run(t, true, false, nil)
		if !r.asked || !r.combined || !r.configured {
			t.Fatalf("asked=%v combined=%v configured=%v; want the question then the first run", r.asked, r.combined, r.configured)
		}
		if !strings.Contains(r.description, "aucune") {
			t.Fatalf("an empty skill selection must read 'aucune': %q", r.description)
		}
		if _, err := os.Stat(codebox.ProjectManifestPath(r.root)); !os.IsNotExist(err) {
			t.Fatalf("no must not write a manifest itself (stat err = %v)", err)
		}
	})
	t.Run("no completed setup", func(t *testing.T) {
		r := run(t, false, true, []string{"official/rgaa"})
		if r.asked || !r.combined {
			t.Fatalf("asked=%v combined=%v; want no question and the first run", r.asked, r.combined)
		}
	})
}

// TestInitRefusesModelFromUnconfiguredProvider is the #764 regression: a
// --model whose platform is not configured was accepted, and the agent then
// exited at once with no message.
func TestInitRefusesModelFromUnconfiguredProvider(t *testing.T) {
	setupTestEnv(t)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"}},
	}); err != nil {
		t.Fatal(err)
	}
	originalCatalogue := catalogueModelWarningFn
	catalogueModelWarningFn = func(string, string) (string, error) { return "", nil }
	t.Cleanup(func() { catalogueModelWarningFn = originalCatalogue })
	root := initTestProject(t)
	opts := initOptions{
		Root: root, Model: "openai-compatible/x", Yes: true,
		Set: map[string]bool{"root": true, "model": true},
	}
	code, err := initRun(opts, bufio.NewReader(strings.NewReader("")), false)
	if code == 0 || err == nil || !strings.Contains(err.Error(), "Mistral AI") || !strings.Contains(err.Error(), "openai-compatible") {
		t.Fatalf("initRun --model openai-compatible/x with only Mistral = %d, %v; want an error naming Mistral AI", code, err)
	}
	if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(statErr) {
		t.Fatalf("a refused model must not write the project (stat error: %v)", statErr)
	}

	// The same plumbing accepts a model of the configured platform.
	opts.Model = "mistral/mistral-large-latest"
	if code, err := initRun(opts, bufio.NewReader(strings.NewReader("")), false); code != 0 || err != nil {
		t.Fatalf("initRun --model mistral/… = %d, %v; want success", code, err)
	}
}

// TestInitCmdOffersMachineSetupReuse pins #771: an interactive 'codebox init'
// on a project with no configuration asks the same reuse question as plain
// 'codebox'; "Non" opens the three steps, and a flag that already answers
// the setup skips the question.
func TestInitCmdOffersMachineSetupReuse(t *testing.T) {
	type result struct {
		root, title string
		asked       bool
		combined    bool
	}
	run := func(t *testing.T, answer bool, extra ...string) result {
		t.Helper()
		clearLaunchChoiceEnv(t)
		setupTestEnv(t)
		var r result
		r.root = initTestProject(t)
		stubInitSkillResolver(t)
		stubCatalogueCheck(t, func(string, string) (string, error) { return "", nil })
		settingsPath, err := codebox.UserSettingsPath()
		if err != nil {
			t.Fatal(err)
		}
		if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
			Providers:    []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
			DefaultModel: "mistral/devstral-medium-latest",
			LastSkills:   []string{"official/rgaa"},
		}); err != nil {
			t.Fatal(err)
		}
		origTTY, origStdout := initTTYFn, initStdoutTTYFn
		origCompleted, origReuse, origCombined := setupCompletedFn, reusePreviousSetupFn, combinedFirstRunFn
		t.Cleanup(func() {
			initTTYFn, initStdoutTTYFn = origTTY, origStdout
			setupCompletedFn, reusePreviousSetupFn, combinedFirstRunFn = origCompleted, origReuse, origCombined
		})
		initTTYFn = func() bool { return true }
		initStdoutTTYFn = func() bool { return true }
		setupCompletedFn = func() (bool, error) { return true, nil }
		reusePreviousSetupFn = func(title, _ string) (bool, error) {
			r.asked, r.title = true, title
			return answer, nil
		}
		combinedFirstRunFn = func(initOptions, *bufio.Reader) (int, error) {
			r.combined = true
			return 0, nil
		}
		var code int
		captureStdout(t, func() {
			code, err = initCmd(append([]string{"--root", r.root}, extra...))
		})
		if err != nil || code != 0 {
			t.Fatalf("init = %d, %v", code, err)
		}
		return r
	}
	t.Run("yes", func(t *testing.T) {
		r := run(t, true)
		if !r.asked || r.combined {
			t.Fatalf("asked=%v combined=%v; want the question and no three steps", r.asked, r.combined)
		}
		if r.title != "Reprendre la configuration de ce poste ?" {
			t.Fatalf("title = %q", r.title)
		}
		pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(r.root))
		if err != nil || !equalStringSlices(pm.Skills, []string{"official/rgaa"}) {
			t.Fatalf("manifest skills = %v, err = %v", pm.Skills, err)
		}
	})
	t.Run("no", func(t *testing.T) {
		r := run(t, false)
		if !r.asked || !r.combined {
			t.Fatalf("asked=%v combined=%v; want the question then the three steps", r.asked, r.combined)
		}
		if _, err := os.Stat(codebox.ProjectManifestPath(r.root)); !os.IsNotExist(err) {
			t.Fatalf("no must not write a manifest itself (stat err = %v)", err)
		}
	})
	t.Run("--github still asks", func(t *testing.T) {
		r := run(t, false, "--github")
		if !r.asked || !r.combined {
			t.Fatalf("asked=%v combined=%v; --github answers no setup question", r.asked, r.combined)
		}
	})
	t.Run("--provider answers the setup", func(t *testing.T) {
		r := run(t, true, "--provider", "mistral")
		if r.asked || !r.combined {
			t.Fatalf("asked=%v combined=%v; an explicit platform must skip the question", r.asked, r.combined)
		}
	})
}
