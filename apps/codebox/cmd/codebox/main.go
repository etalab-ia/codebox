// Command codebox is a single Go binary that replaces the original justfile.
// It manages an OpenCode or Pi sandbox in Microsandbox or agent-vm.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "codebox:", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	// Hidden flag for CI (msb-runtime-watch workflow): prints the Microsandbox
	// SDK version the binary embeds, without touching config or runtimes.
	if len(args) == 1 && args[0] == "-print-msb-sdk-version" {
		fmt.Println(codebox.MSBSDKVersion())
		return 0, nil
	}

	// Parse arguments before the legacy dotenv load: `config explain`
	// reports the new resolver's view (flags > CODEBOX_* env > project >
	// user > default), and a legacy .env must not leak into that view as
	// pseudo-env. The config command dispatches with the process
	// environment exactly as the user set it.
	parsed, err := parseArgs(args)
	if err != nil {
		return 2, err
	}
	var acpOutput *os.File
	if parsed.action == "acp" {
		acpOutput = os.Stdout
		os.Stdout = os.Stderr
		defer func() { os.Stdout = acpOutput }()
	}
	if parsed.action == "config" {
		return configCmd(parsed)
	}
	// auth runs before any config load: credential operations must not
	// depend on a workspace, a .env or a resolved runtime.
	if parsed.action == "auth" {
		return authCmd(parsed.authArgs)
	}
	// setup runs before any config load: a first-run wizard must not depend
	// on a .env or a resolved runtime (P11).
	if parsed.action == "setup" {
		return setupCmd(parsed.setupArgs)
	}
	cfg := codebox.LoadConfigEnvQuiet()
	// A launch must never run with an empty backend password: an unreadable
	// state dir cannot fall back to a value, so the generation failure is
	// surfaced before anything dispatches.
	if cfg.PasswordErr != nil {
		return 1, cfg.PasswordErr
	}
	cfg.CodeboxVersion = version
	cfg.GuestCredentialsAcknowledged = parsed.ackGuestCreds
	if parsed.networkMode != "" {
		mode, err := codebox.ParseNetworkMode(parsed.networkMode)
		if err != nil {
			return 2, err
		}
		cfg.NetworkMode = mode
		cfg.NetworkModeErr = nil
	}
	if parsed.version {
		printBuildInfo()
		return 0, nil
	}

	// Project identity (P05/P06): the backends are bound to the current
	// project's instance so lifecycle operations are project-scoped. A
	// missing registry entry is not an error here — discovery derives the
	// deterministic instance name; registration happens at first start.
	pc, projErr := codebox.DiscoverProject(".")
	instance := ""
	if projErr == nil {
		instance = pc.InstanceName()
	}
	// The project credentialRef is read from the discovered root, not from
	// cwd: invoked from a subdirectory of a worktree, a cwd-relative read
	// would miss the manifest and silently inject the user-level credential.
	projectRoot := "."
	if projErr == nil {
		projectRoot = pc.Root
	}
	if projErr == nil && (parsed.action == "init" || isLaunchAction(parsed.action)) {
		if err := codebox.RecoverProjectUpdate(codebox.DefaultFS, projectRoot); err != nil {
			return 1, fmt.Errorf("impossible de récupérer la mise à jour des dépendances du projet : %w\nSi la récupération a refusé de modifier les fichiers gérés, inspectez .codebox/update-journal.json avant de relancer", err)
		}
	}
	// The sealed transfer source (P22/P12).
	cfg = withProjectRootAsWorkspaceSource(cfg, pc, projErr)
	if isLaunchAction(parsed.action) || parsed.action == "workspace" {
		if warn := workspaceDirOverrideWarning(cfg, pc, projErr); warn != "" {
			fmt.Fprint(os.Stderr, warn)
		}
	}
	// A project with no configuration yet is offered one before the guest is
	// built (P12): the launch would otherwise pick every default silently, and
	// the choices it made would be invisible until someone read the review.
	// Read-only actions are never gated on it.
	if projErr == nil && isLaunchAction(parsed.action) {
		// configured is belt-and-braces: every false path also returns an
		// error, but a future caller must not read "no error" as "go ahead".
		configured, code, err := offerProjectInit(projectRoot, parsed)
		if err != nil || !configured {
			return code, err
		}
	}
	if projErr == nil && isLaunchAction(parsed.action) {
		packages, skillIDs, managed, localOnly, err := codebox.LoadProjectSkillState(codebox.DefaultFS, projectRoot, codebox.DefaultStateDir(), instance)
		if err != nil {
			return 1, fmt.Errorf("impossible de résoudre les skills pinnées du projet avant de modifier le runtime : %w", err)
		}
		cfg.ProjectSkills = packages
		cfg.ProjectSkillIDs = skillIDs
		cfg.ProjectSkillsManaged = managed
		cfg.ProjectSkillsLocalOnly = localOnly
	}
	// The GitHub origin is non-secret metadata. Resolve it only when this
	// project has a host-local approval for the optional GitHub binding; a
	// repository remote alone must never activate guest credentials.
	if projErr == nil && isLaunchAction(parsed.action) {
		remote, err := projectGitHubRemote(projectRoot, codebox.DefaultStateDir(), instance)
		if err != nil {
			return 1, fmt.Errorf("le flux GitHub approuvé ne peut pas utiliser l'origine de ce projet ; aucune modification du runtime n'a été faite : %w", err)
		} else {
			cfg.GitHubRemote = remote
		}
	}
	// The project manifest's runtime and isolation choices (P12b). They are
	// applied here, after discovery, because they are resolved from the
	// discovered root; the flag and the exported variable still win, per the
	// configuration contract (#29). Resolving them before any backend is
	// constructed is what makes them effective rather than merely displayed.
	manifestRuntime, manifestIsolation := projectRuntimeIsolation(projectRoot)
	// The agent harness (#176). Like the runtime and isolation, it is resolved
	// after discovery and before any backend is constructed: the backends read
	// cfg.Harness when they are built.
	harness, harnessErr := resolveHarnessSelection(parsed.harness, projectRoot)
	if harnessErr != nil {
		if isLaunchAction(parsed.action) {
			return 2, harnessErr
		}
		fmt.Fprintf(os.Stderr, "Attention : %v ; utilisation de l'agent par défaut\n", harnessErr)
	}
	cfg.Harness = harness
	var launch *codebox.LaunchUX
	if isLaunchAction(parsed.action) && runtimeUsesMicrosandbox(parsed.runtime, manifestRuntime) {
		launch = codebox.NewLaunchUX(projectRoot, harness.DisplayName())
		launch.TimingStore = codebox.DefaultLaunchTimingStore()
	}
	// Resolve the isolation level before any backend is constructed: the
	// backends read cfg.Isolation at construction time, so applying the flag
	// afterwards would leave them in the wrong mode.
	cfg, isoErr := applyIsolation(cfg, parsed.isolation, manifestIsolation)
	// A harness without a server mode cannot run in backend isolation. The
	// pair is checked as soon as both are known, so the refusal happens before
	// a guest is created rather than when the launch finds nothing to attach to.
	if isoErr == nil {
		if err := codebox.ValidateHarnessIsolation(cfg.EffectiveHarness(), cfg.Isolation); err != nil {
			if isLaunchAction(parsed.action) {
				return 2, err
			}
			fmt.Fprintf(os.Stderr, "Attention : %v\n", err)
		}
	}
	// Guest sizing from the project manifest (P12b). A malformed value is
	// fatal only where the guest would actually be created; read-only
	// commands keep working, which is when the user needs them.
	cfg, resErr := applyProjectSandboxResources(cfg, projectRoot)
	if resErr != nil {
		if isLaunchAction(parsed.action) {
			return 1, resErr
		}
		fmt.Fprintf(os.Stderr, "Attention : %v ; utilisation du dimensionnement de sandbox par défaut\n", resErr)
	}
	if isLaunchAction(parsed.action) && runtimeUsesMicrosandbox(parsed.runtime, manifestRuntime) {
		cfg, resErr = enforceHostResourceLimits(cfg, projectRoot, launch)
		if resErr != nil {
			return 1, resErr
		}
	}
	cfg.CredentialRef = resolveCredentialRef(projectRoot)

	// Managed OpenCode configuration (P10): the model selection from the
	// typed resolver (CODEBOX_MODEL > manifest > user settings), the
	// composed OPENCODE_CONFIG_CONTENT carrying it, field conflicts
	// surfaced against the project config, and execution inputs gated
	// behind the host-local trust record.
	mcpSelection, mcpErr := resolveMCPSelection(projectRoot)
	if mcpErr != nil {
		if isLaunchAction(parsed.action) {
			return 1, fmt.Errorf("impossible de résoudre la sélection MCP gérée du projet : %w", mcpErr)
		}
		fmt.Fprintf(os.Stderr, "Attention : la sélection MCP gérée du projet est illisible (%v) ; poursuite sans elle\n", mcpErr)
	}
	mcpSelection, err = applyBrowserFlag(mcpSelection, parsed.browser, harness, runtimeUsesMicrosandbox(parsed.runtime, manifestRuntime))
	if err != nil {
		return 2, err
	}
	// --no-browser retires the browser for this launch too; the stored value
	// is cleared from the manifest by rememberLaunchOptions below (#737).
	if parsed.noBrowser {
		mcpSelection = slices.DeleteFunc(mcpSelection, func(id string) bool {
			return id == "chrome-devtools"
		})
	}
	modelSelection := resolveModelSelection(projectRoot)
	providerSettings, providerErr := resolveProviderSettingsAt(projectRoot)
	if providerErr != nil {
		if isLaunchAction(parsed.action) {
			return 1, fmt.Errorf("impossible de résoudre les plateformes d'inférence : %w", providerErr)
		}
		fmt.Fprintf(os.Stderr, "Attention : les plateformes d'inférence ne peuvent pas être résolues (%v) ; poursuite sans elles\n", providerErr)
	} else {
		cfg.Providers, providerErr = codebox.ResolveProviders(providerSettings)
		if providerErr != nil {
			if isLaunchAction(parsed.action) {
				return 1, fmt.Errorf("impossible de résoudre les plateformes d'inférence : %w", providerErr)
			}
			fmt.Fprintf(os.Stderr, "Attention : les plateformes d'inférence ne peuvent pas être résolues (%v) ; poursuite sans elles\n", providerErr)
		}
	}
	if isLaunchAction(parsed.action) {
		warnIfLocalModelServerUnreachable(cfg.Providers, launch)
	}
	var albertModels []codebox.AlbertModelConfig
	if providersContain(cfg.Providers, codebox.ProviderAlbert) {
		albertModels = resolveEnabledAlbertModelsForProject(projectRoot, modelSelection)
	}
	overlay := codebox.ManagedOverlay{
		Model:         modelSelection,
		Models:        albertModels,
		Providers:     resolveProviderOverlaysForProject(projectRoot, cfg.Providers, modelSelection),
		AlbertEnabled: providersContain(cfg.Providers, codebox.ProviderAlbert) && len(albertModels) > 0,
		MCPConnectors: mcpSelection,
		AllowWebTools: cfg.NetworkMode.Effective().AllowsWebTools(),
	}
	if isLaunchAction(parsed.action) && runtimeUsesMicrosandbox(parsed.runtime, manifestRuntime) {
		switch cfg.NetworkMode.Effective() {
		case codebox.NetworkModeRegistries:
			fmt.Fprintln(os.Stderr, "Mode réseau temporaire : registries (registres de paquets autorisés en plus du mode strict ; webfetch/websearch désactivés). Un lancement standard revient en mode strict.")
		case codebox.NetworkModeOpen:
			fmt.Fprintln(os.Stderr, "Attention : mode réseau temporaire open (accès Internet public et webfetch/websearch autorisés pour cette session ; LAN privé bloqué). Un lancement standard revient en mode strict.")
		}
	}
	conflictMsg, err := opencodeConfigReview(projectRoot, overlay)
	startPath := isLaunchAction(parsed.action)
	if err != nil {
		// A malformed project config is fatal only on the paths that would
		// load it: read-only commands (stop, check, logs, shell) must keep
		// working on a project whose config is broken — that is exactly when
		// the user needs them.
		if !startPath {
			fmt.Fprintf(os.Stderr, "Attention : la configuration OpenCode du projet est illisible (%v) ; poursuite sans l'analyse des conflits\n", err)
		} else {
			return 1, err
		}
	}
	if conflictMsg != "" {
		if launch != nil && launch.Terminal {
			launch.AddWarning("des réglages OpenCode du projet sont remplacés par les réglages gérés ; détail : codebox config explain")
		} else {
			fmt.Fprintf(os.Stderr, "Attention : des champs OpenCode gérés diffèrent de la configuration du projet :\n%s\n", conflictMsg)
		}
	}
	// Trust gate (P10): project plugins and MCP commands execute code at
	// OpenCode config load, and Pi runs the project's own extensions and
	// settings at launch, so starting a runtime for this project requires
	// every execution input to be approved at its current content hash. A
	// changed file is a new decision, not an inherited one. Only start paths
	// are gated: stop, check, logs and shell operate on an existing guest.
	if startPath {
		if err := codebox.ValidateOpenCodeBackend(cfg); err != nil {
			return 2, err
		}
		if err := requireTrustedExecutionInputs(projectRoot); err != nil {
			return 1, err
		}
	}

	// bindings manages the host-local per-project credential binding
	// approvals (P09). It needs the project instance, so it runs after
	// discovery and before any runtime is constructed.
	if parsed.action == "bindings" {
		if projErr != nil {
			return 2, fmt.Errorf("bindings exige un dossier de projet : %v", projErr)
		}
		return bindingsCmd(parsed.bindingsArgs, instance)
	}

	// trust manages the host-local approval of execution-relevant project
	// inputs (P10). It runs before any runtime is constructed.
	if parsed.action == "trust" {
		if projErr != nil {
			return 2, fmt.Errorf("trust exige un dossier de projet : %v", projErr)
		}
		return trustCmd(parsed.trustArgs, pc.Root)
	}

	// init writes the minimal project configuration (P12b). It runs before
	// any runtime is constructed and needs only a directory, so a machine that
	// cannot run a guest yet can still be configured.
	if parsed.action == "init" {
		return initCmd(parsed.initArgs)
	}

	// workspace manages the sealed guest workspace (P22): the transfer
	// manifest, the per-file re-inclusion decisions, the refresh, and the
	// reviewed change export. It needs the instance name, so it runs after
	// discovery like bindings; the transfer source is the configured
	// workspace dir, which discovery has already set.
	if parsed.action == "workspace" {
		if projErr != nil {
			return 2, fmt.Errorf("workspace exige un dossier de projet : %v", projErr)
		}
		return workspaceCmd(parsed.workspaceArgs, cfg, instance)
	}

	// The dispatcher and its backends are built from the resolved config,
	// bound to the project instance when discovery succeeded. Discovery
	// failure falls back to the legacy singleton rather than blocking
	// lifecycle commands on a non-Git directory.
	var d *codebox.Dispatcher
	if projErr == nil {
		d = codebox.NewDispatcherForInstance(cfg, instance)
		d.ProjectName = pc.Name
	} else {
		d = codebox.NewDispatcher(cfg)
	}
	if parsed.action != "acp" && isTTY() {
		d.ConfirmStopConflict = confirmStopConflictFn
	}
	d.SetOpenCodeOverlay(overlay)
	if launch != nil {
		d.SetLaunchUX(launch)
		launch.RecordModel(modelSelection)
		for _, model := range overlay.Models {
			if modelSelection == "albert/"+model.ID {
				launch.RecordModel(model.Name)
			}
		}
	}

	// These actions resolve their own target (or need none), so they must not be
	// gated on a configured runtime. check consumes the isolation level, so it
	// is the one action here that must surface a deferred isolation error.
	switch parsed.action {
	case "help":
		usage()
		return 0, nil
	case "version":
		printBuildInfo()
		return 0, nil
	case "stop":
		if parsed.stopAll {
			return 0, d.StopAll(context.Background())
		}
		return 0, d.Stop(context.Background())
	case "check":
		if isoErr != nil {
			return 2, isoErr
		}
		return 0, d.Check(context.Background(), nil)
	}

	// Precedence: an explicit flag, then an exported RUNTIME, then the project
	// manifest's choice, then the built-in default (P12b).
	runtimePreference := os.Getenv("RUNTIME")
	if runtimePreference == "" {
		runtimePreference = string(manifestRuntime)
	}
	rt, err := codebox.ResolveRuntime(parsed.runtime, runtimePreference)
	if err != nil {
		return 2, err
	}
	if len(cfg.ProjectSkills) > 0 && rt != codebox.RuntimeMicrosandbox {
		return 2, fmt.Errorf("les skills du projet exigent actuellement le runtime Microsandbox isolé ; aucune modification du runtime n'a été faite")
	}
	// A typo in ISOLATION must not block commands that never read it, so it is
	// validated only here, where the level is actually consumed.
	if isoErr != nil {
		return 2, isoErr
	}
	// Remember the explicit launch flags in the project manifest (#737) so a
	// plain `codebox` reuses them and does not recreate the sandbox. All the
	// harness, isolation, browser, runtime and project-skills checks have
	// passed by now, so a refused flag is never stored. The write happens
	// before the backend starts; a write failure never blocks the launch.
	if projErr == nil && isLaunchAction(parsed.action) {
		if _, err := rememberLaunchOptions(projectRoot, parsed, rt); err != nil {
			fmt.Fprintf(os.Stderr, "Attention : impossible de mémoriser les options de lancement (%v) ; elles s'appliquent à ce lancement seulement\n", err)
		}
	}

	switch parsed.action {
	case "acp":
		return acpCmd(d, cfg, rt, os.Stdin, acpOutput, os.Stderr)
	case "attach":
		return attachCmd(d, cfg, rt, instance, projectRoot, overlay)
	case "doctor":
		code, err := lifecycleCmd(d, rt, parsed.action, parsed.follow)
		reportLocalModelServerDoctor(os.Stdout, cfg.Providers)
		return code, err
	case "recreate":
		// Without a project folder there is no checkout to back the
		// sandbox's work up into.
		if projErr != nil {
			return recreateCmd(d, cfg, rt, instance, "")
		}
		return recreateCmd(d, cfg, rt, instance, projectRoot)
	case "start", "logs", "shell", "restart", "clean":
		return lifecycleCmd(d, rt, parsed.action, parsed.follow)
	default:
		return 2, fmt.Errorf("Argument inconnu : %s", parsed.action)
	}
}

func runtimeUsesMicrosandbox(runtimeFlag string, manifestRuntime codebox.Runtime) bool {
	preference := os.Getenv("RUNTIME")
	if preference == "" {
		preference = string(manifestRuntime)
	}
	runtime, err := codebox.ResolveRuntime(runtimeFlag, preference)
	return err == nil && runtime == codebox.RuntimeMicrosandbox
}

func resolveMCPSelection(projectRoot string) ([]string, error) {
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	ids, err := codebox.ValidateMCPConnectorIDs(manifest.MCPConnectors)
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// applyBrowserFlag adds the chrome-devtools MCP to the managed selection when
// --browser is set (#662). The browser profile exists only for OpenCode on
// Microsandbox (msbApplicableMCPs), so any other pair is refused rather than
// silently launched without a browser.
func applyBrowserFlag(selection []string, browser bool, harness codebox.Harness, microsandbox bool) ([]string, error) {
	if !browser {
		return selection, nil
	}
	if harness == codebox.HarnessPi {
		return nil, fmt.Errorf("--browser exige l'agent OpenCode : le navigateur chrome-devtools n'est pas disponible avec pi")
	}
	if !microsandbox {
		return nil, fmt.Errorf("--browser exige le runtime Microsandbox : le navigateur chrome-devtools n'est pas disponible avec agent-vm")
	}
	if slices.Contains(selection, "chrome-devtools") {
		return selection, nil
	}
	return append(selection, "chrome-devtools"), nil
}

// withProjectRootAsWorkspaceSource points the sealed transfer source at the
// discovered project root when the user has not configured one.
//
// Under the sealed model (P22) WORKSPACE_DIR is the source whose filtered
// content is transferred into the guest. The historical default (./workspace,
// an empty subdirectory) would provision a guest with nothing in it, and the
// user would see a working agent and an empty project rather than an error.
// An explicit WORKSPACE_DIR/PROJECT_DIR is always honoured as given, and a
// discovery failure leaves the configured value alone.
func withProjectRootAsWorkspaceSource(cfg codebox.Config, pc codebox.ProjectContext, projErr error) codebox.Config {
	if cfg.WorkspaceDirSet || projErr != nil {
		return cfg
	}
	cfg.WorkspaceDir = pc.Root
	return cfg
}

// workspaceDirOverrideWarning returns a prominent French warning when an
// explicit WORKSPACE_DIR / PROJECT_DIR points at a different directory than
// the discovered project root, and "" when there is no override or they match.
func workspaceDirOverrideWarning(cfg codebox.Config, pc codebox.ProjectContext, projErr error) string {
	if !cfg.WorkspaceDirSet || projErr != nil || strings.TrimSpace(pc.Root) == "" {
		return ""
	}
	if sameWorkspacePath(cfg.WorkspaceDir, pc.Root) {
		return ""
	}
	envName := cfg.WorkspaceDirEnv
	if envName == "" {
		envName = "WORKSPACE_DIR"
	}
	return fmt.Sprintf("Avertissement : la source du workspace est remplacée par %s=%s (racine du projet : %s)\n",
		envName, cfg.WorkspaceDir, pc.Root)
}

func sameWorkspacePath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

// applyIsolation resolves the effective isolation level: an explicit flag
// wins, then an exported ISOLATION, then the project manifest's choice, then
// the built-in default. A project value only decides when nothing higher does,
// so a one-off `--isolation backend` still overrides what the project
// recorded. It exists as a separate step because the backends read
// cfg.Isolation when they are constructed: resolving the level after building
// the dispatcher would leave them in the wrong mode.
func applyIsolation(cfg codebox.Config, flag string, project codebox.Isolation) (codebox.Config, error) {
	preference, preferenceErr := cfg.Isolation, cfg.IsolationErr
	if project != "" {
		// An exported but EMPTY value is treated as "not set" for both
		// ISOLATION and RUNTIME: an empty string selects nothing, so it must
		// not silently suppress the project's choice.
		if strings.TrimSpace(os.Getenv("ISOLATION")) == "" {
			// The project choice replaces the built-in default, not an
			// exported value: env beats project.
			preference, preferenceErr = project, nil
		}
	}
	iso, err := codebox.ResolveIsolationLevel(flag, preference, preferenceErr)
	if err != nil {
		return cfg, err
	}
	cfg.Isolation = iso
	// The level is resolved now, so a deferred env error would be stale.
	cfg.IsolationErr = nil
	return cfg, nil
}

// projectRuntimeIsolation reads the project manifest's runtime and isolation
// choices, returning empty values when there is no manifest. A malformed value
// is left for the consumer to reject: ResolveRuntime and ResolveIsolation
// already produce the messages for an unknown name.
func projectRuntimeIsolation(projectRoot string) (codebox.Runtime, codebox.Isolation) {
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot))
	if err != nil {
		return "", ""
	}
	return codebox.Runtime(pm.Runtime), codebox.Isolation(pm.Isolation)
}

// parsedArgs is the result of a single pass over argv. Commands, runtime flags,
// the isolation flag, and the version flag may appear in any order.
type parsedArgs struct {
	// action is "attach" (the default) or one of the named commands.
	action string
	// runtime is the raw --microsandbox/--agent-vm flag, or "--"+X for
	// --runtime X, or "".
	runtime string
	// harness is the raw --harness value (opencode or pi), or "".
	harness string
	// isolation is the raw --isolation value (backend or full), or "".
	isolation string
	// networkMode is the raw --network value (strict, registries, open), or "".
	networkMode string
	// stopAll records the explicit --all flag: `stop --all` stops every
	// managed instance, not just the current project's (P06).
	stopAll bool
	// follow records the explicit logs --follow flag. Finite output is the
	// default so pipes and one-shot diagnostics always terminate.
	follow bool
	// ackGuestCreds records --acknowledge-guest-credentials (P09): required
	// to start an agent-vm runtime, which transports the credential into
	// the guest in plaintext.
	ackGuestCreds bool
	// browser records --browser (#662): add the chrome-devtools MCP to the
	// managed selection for this launch (OpenCode on Microsandbox only).
	browser bool
	// noBrowser records --no-browser (#737): remove the stored chrome-devtools
	// MCP from the project manifest, going back to the default.
	noBrowser bool
	version   bool
	// configArgs holds the words after the config command.
	configArgs []string
	// authArgs holds the words after the auth command.
	authArgs []string
	// bindingsArgs holds the words after the bindings command.
	bindingsArgs []string
	// trustArgs holds the words after the trust command.
	trustArgs []string
	// workspaceArgs holds the words after the workspace command.
	workspaceArgs []string
	// initArgs holds the words after the init command.
	initArgs []string
	// setupArgs holds the words after the setup command.
	setupArgs []string
}

// actionNames lists the commands that can be typed. It deliberately excludes
// "code": a bare invocation launches the selected runtime (Microsandbox/full
// by default), so there is no such command to type. "version" is accepted as a
// convenience beyond the TypeScript CLI, which exposes only -V/--version.
var actionNames = map[string]bool{
	"start": true, "stop": true, "check": true, "logs": true, "shell": true,
	"restart": true, "recreate": true, "clean": true, "doctor": true,
	"help": true, "version": true, "config": true, "acp": true,
	"auth": true, "bindings": true,
	"workspace": true,
	"init":      true,
}

func runtimeFlag(a string) bool {
	return a == "--microsandbox" || a == "--agent-vm"
}

// parseArgs mirrors the TypeScript CLI's parser: a single pass that accepts the
// action and runtime flags in any order, and rejects anything unrecognised
// rather than silently ignoring it. The isolation flag takes a value, either
// as the next token (--isolation full) or inline (--isolation=full), so the
// pass is index-based to consume the value. --runtime and --harness take a
// value the same way --isolation does.
func parseArgs(args []string) (parsedArgs, error) {
	var p parsedArgs
	actionSet := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case runtimeFlag(a):
			if p.runtime != "" && p.runtime != a {
				return p, fmt.Errorf("Sélectionnez exactement un runtime.")
			}
			p.runtime = a
		case a == "--isolation" || strings.HasPrefix(a, "--isolation="):
			value := ""
			if a == "--isolation" {
				if i+1 >= len(args) {
					return p, fmt.Errorf("--isolation exige une valeur : backend ou full")
				}
				i++
				value = args[i]
			} else {
				value = strings.TrimPrefix(a, "--isolation=")
			}
			if value == "" {
				return p, fmt.Errorf("--isolation exige une valeur : backend ou full")
			}
			if p.isolation != "" && p.isolation != value {
				return p, fmt.Errorf("Sélectionnez exactement un niveau d'isolation.")
			}
			p.isolation = value
		case a == "--network" || strings.HasPrefix(a, "--network="):
			value := ""
			if a == "--network" {
				if i+1 >= len(args) {
					return p, fmt.Errorf("--network exige une valeur : strict, registries ou open")
				}
				i++
				value = args[i]
			} else {
				value = strings.TrimPrefix(a, "--network=")
			}
			if value == "" {
				return p, fmt.Errorf("--network exige une valeur : strict, registries ou open")
			}
			if p.networkMode != "" && p.networkMode != value {
				return p, fmt.Errorf("Sélectionnez exactement un mode réseau.")
			}
			p.networkMode = value
		case a == "--runtime" || strings.HasPrefix(a, "--runtime="):
			value := ""
			if a == "--runtime" {
				if i+1 >= len(args) {
					return p, fmt.Errorf("--runtime exige une valeur : microsandbox ou agent-vm")
				}
				i++
				value = args[i]
			} else {
				value = strings.TrimPrefix(a, "--runtime=")
			}
			if value == "" {
				return p, fmt.Errorf("--runtime exige une valeur : microsandbox ou agent-vm")
			}
			flag := "--" + value
			// Validate first: an unknown value is a more precise error than a conflict.
			if _, err := codebox.ResolveRuntime(flag, ""); err != nil {
				return p, err
			}
			if p.runtime != "" && p.runtime != flag {
				return p, fmt.Errorf("Sélectionnez exactement un runtime.")
			}
			p.runtime = flag
		case a == "--harness" || strings.HasPrefix(a, "--harness="):
			value := ""
			if a == "--harness" {
				if i+1 >= len(args) {
					return p, fmt.Errorf("--harness exige une valeur : opencode ou pi")
				}
				i++
				value = args[i]
			} else {
				value = strings.TrimPrefix(a, "--harness=")
			}
			// Required: ResolveHarness("") returns the default without an error.
			if value == "" {
				return p, fmt.Errorf("--harness exige une valeur : opencode ou pi")
			}
			if _, err := codebox.ResolveHarness(value); err != nil {
				return p, err
			}
			if p.harness != "" && p.harness != value {
				return p, fmt.Errorf("Sélectionnez exactement un agent.")
			}
			p.harness = value
		case a == "-h" || a == "--help":
			p.action = "help"
			actionSet = true
		case a == "-V" || a == "--version" || a == "-v":
			p.version = true
		case a == "--all":
			if p.stopAll {
				return p, fmt.Errorf("--all ne peut être fourni qu'une fois")
			}
			p.stopAll = true
		case a == "--follow":
			if p.follow {
				return p, fmt.Errorf("--follow ne peut être fourni qu'une fois")
			}
			p.follow = true
		case a == "--acknowledge-guest-credentials":
			p.ackGuestCreds = true
		case a == "--browser":
			p.browser = true
		case a == "--no-browser":
			p.noBrowser = true
		case a == "config" && !actionSet:
			p.action = "config"
			actionSet = true
			// Everything after the config command belongs to it.
			p.configArgs = args[i+1:]
			return p, nil
		case a == "auth" && !actionSet:
			p.action = "auth"
			actionSet = true
			// Everything after the auth command belongs to it.
			p.authArgs = args[i+1:]
			return p, nil
		case a == "bindings" && !actionSet:
			p.action = "bindings"
			actionSet = true
			// Everything after the bindings command belongs to it.
			p.bindingsArgs = args[i+1:]
			return p, nil
		case a == "workspace" && !actionSet:
			p.action = "workspace"
			actionSet = true
			// Everything after the workspace command belongs to it.
			p.workspaceArgs = args[i+1:]
			return p, nil
		case a == "init" && !actionSet:
			p.action = "init"
			actionSet = true
			// Everything after the init command belongs to it.
			p.initArgs = args[i+1:]
			return p, nil
		case a == "trust" && !actionSet:
			p.action = "trust"
			actionSet = true
			// Everything after the trust command belongs to it.
			p.trustArgs = args[i+1:]
			return p, nil
		case a == "setup" && !actionSet:
			p.action = "setup"
			actionSet = true
			// Everything after the setup command belongs to it.
			p.setupArgs = args[i+1:]
			return p, nil
		case actionNames[a] && !actionSet:
			p.action = a
			actionSet = true
		case a == "code":
			return p, fmt.Errorf("La commande 'code' a été supprimée : lancez 'codebox' sans commande pour démarrer le runtime sélectionné (Microsandbox/full par défaut).")
		default:
			return p, fmt.Errorf("Argument inconnu : %s", a)
		}
	}
	if p.action == "" {
		p.action = "attach"
	}
	if p.follow && p.action != "logs" {
		return p, fmt.Errorf("--follow est réservé à la commande logs")
	}
	if p.browser && p.noBrowser {
		return p, fmt.Errorf("Sélectionnez --browser ou --no-browser, pas les deux.")
	}
	return p, nil
}

// resolveCredentialRef applies the credential-reference precedence (P09):
// CODEBOX_CREDENTIAL_REF > project manifest credentialRef > user settings
// credentialRef. The manifest is read from the discovered project root, not
// from cwd: invoked from a subdirectory of a worktree, a cwd-relative read
// would miss it and silently inject the user-level credential into that
// project's sandbox. Reads are best-effort: a missing file means "no
// reference", and a malformed one is reported by `config explain`, not by
// every command that might start a runtime.
func resolveCredentialRef(projectRoot string) string {
	if v := strings.TrimSpace(os.Getenv("CODEBOX_CREDENTIAL_REF")); v != "" {
		return v
	}
	if pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot)); err == nil && pm.CredentialRef != "" {
		return pm.CredentialRef
	}
	return resolveUserCredentialRef()
}

func resolveUserCredentialRef() string {
	if path, err := codebox.UserSettingsPath(); err == nil {
		if us, err := codebox.ReadUserSettings(codebox.DefaultFS, path); err == nil {
			return us.CredentialRef
		}
	}
	return ""
}

// resolveModelSelection applies the model precedence (P10):
// CODEBOX_MODEL > project manifest > user settings. Empty means the
// embedded default, which the overlay applies itself.
func resolveModelSelection(projectRoot string) string {
	if v := strings.TrimSpace(os.Getenv("CODEBOX_MODEL")); v != "" {
		return canonicalAlbertModelRef(v)
	}
	if pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot)); err == nil && pm.Model != "" {
		return canonicalAlbertModelRef(pm.Model)
	}
	if path, err := codebox.UserSettingsPath(); err == nil {
		if us, err := codebox.ReadUserSettings(codebox.DefaultFS, path); err == nil && us.DefaultModel != "" {
			return canonicalAlbertModelRef(us.DefaultModel)
		}
	}
	return ""
}

// resolveHarnessSelection applies the harness precedence (#176, #661):
// --harness > CODEBOX_HARNESS > project manifest > default (OpenCode). An unrecognised
// value is an error rather than a silent fallback: running a different agent
// than the project asked for is exactly what this setting exists to prevent.
func resolveHarnessSelection(flag, projectRoot string) (codebox.Harness, error) {
	if flag != "" {
		return codebox.ResolveHarness(flag)
	}
	if v := strings.TrimSpace(os.Getenv("CODEBOX_HARNESS")); v != "" {
		return codebox.ResolveHarness(v)
	}
	if pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot)); err == nil && pm.Harness != "" {
		return codebox.ResolveHarness(pm.Harness)
	}
	return codebox.ResolveHarness("")
}

// resolveProviderSettings reads the connected platforms from the user
// settings. An empty list means the historical Albert-only configuration,
// which the engine applies as its default.
func resolveProviderSettings() ([]codebox.ProviderSettings, error) {
	path, err := codebox.UserSettingsPath()
	if err != nil {
		return nil, err
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, path)
	if err != nil {
		return nil, err
	}
	return us.Providers, nil
}

// resolveProviderSettingsAt applies the project's provider contract when one is
// recorded, falling back to machine settings for existing projects. The legacy
// project credentialRef remains an Albert-only default; an explicit per-provider
// reference takes precedence over it.
func resolveProviderSettingsAt(projectRoot string) ([]codebox.ProviderSettings, error) {
	settings, err := resolveProviderSettings()
	if err != nil {
		return nil, err
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return settings, nil
		}
		return nil, err
	}
	if len(manifest.Providers) > 0 {
		if err := codebox.ValidateProjectProviders(manifest.Providers, settings); err != nil {
			return nil, err
		}
		settings = append([]codebox.ProviderSettings(nil), manifest.Providers...)
	}
	if ref := strings.TrimSpace(manifest.CredentialRef); ref != "" {
		if len(settings) == 0 {
			settings = codebox.DefaultProviderSettings()
		}
		for i := range settings {
			if settings[i].Kind == codebox.ProviderAlbert && strings.TrimSpace(settings[i].CredentialRef) == "" {
				settings[i].CredentialRef = ref
			}
		}
	}
	return settings, nil
}

// probeLocalModelServerFn is the launch-time probe seam for configured
// host-local model servers (Ollama, LM Studio, llama.cpp). Tests replace it so
// launch checks stay hermetic and never touch the host loopback.
var probeLocalModelServerFn = func(ctx context.Context, baseURL string) ([]string, error) {
	return codebox.ProbeLocalModelServer(ctx, nil, baseURL)
}

func localModelServerUnreachableMessage(p codebox.InferenceProvider) string {
	return fmt.Sprintf("le serveur de modèles local %s (%s) ne répond pas ; démarrez-le pour utiliser les modèles locaux, changez-le avec 'codebox init --local-server <port|URL>' ou retirez-le avec 'codebox init --replace --local-server aucun --yes'", p.Name, p.BaseURL)
}

func warnIfLocalModelServerUnreachable(providers []codebox.InferenceProvider, launch *codebox.LaunchUX) {
	for _, p := range providers {
		if p.Kind != codebox.ProviderLocal {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := probeLocalModelServerFn(ctx, p.BaseURL)
		cancel()
		if err == nil {
			continue
		}
		msg := localModelServerUnreachableMessage(p)
		if launch != nil && launch.Terminal {
			launch.AddWarning("%s", msg)
		} else {
			fmt.Fprintf(os.Stderr, "Attention : %s\n", msg)
		}
	}
}

func reportLocalModelServerDoctor(w io.Writer, providers []codebox.InferenceProvider) {
	for _, p := range providers {
		if p.Kind != codebox.ProviderLocal {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		models, err := probeLocalModelServerFn(ctx, p.BaseURL)
		cancel()
		if err != nil {
			fmt.Fprintf(w, "Attention : %s\n", localModelServerUnreachableMessage(p))
			continue
		}
		fmt.Fprintf(w, "Serveur de modèles local : %s (%s) — joignable (%d modèle(s) ; port du poste %d)\n", p.Name, p.BaseURL, len(models), p.LocalPort)
	}
}

func projectManifestModels(projectRoot string) []string {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot))
	if err != nil {
		return nil
	}
	return manifest.Models
}

// resolveProviderOverlays turns the configured platforms into the non-Albert
// provider blocks of the managed OpenCode config. Albert keeps its curated
// model definitions in ManagedOverlay.Models.
func resolveProviderOverlays(providers []codebox.InferenceProvider, activeModels ...string) []codebox.ProviderOverlay {
	return resolveProviderOverlaysForProject("", providers, activeModels...)
}

func resolveProviderOverlaysForProject(projectRoot string, providers []codebox.InferenceProvider, activeModels ...string) []codebox.ProviderOverlay {
	var us codebox.UserSettings
	if path, err := codebox.UserSettingsPath(); err == nil {
		if read, readErr := codebox.ReadUserSettings(codebox.DefaultFS, path); readErr == nil {
			us = read
		}
	}
	projectModels := projectManifestModels(projectRoot)
	hasProjectModels := len(projectModels) > 0
	var out []codebox.ProviderOverlay
	for _, provider := range providers {
		if provider.Kind == codebox.ProviderAlbert {
			continue
		}
		var ids []string
		if hasProjectModels {
			ids = codebox.ProviderModelIDs(projectModels, provider.Kind)
		} else {
			ids = codebox.ProviderModelIDs(us.Models, provider.Kind)
		}
		for _, activeModel := range activeModels {
			activeKind, activeID := codebox.ProviderModelID(activeModel)
			if activeModel != "" && activeKind == provider.Kind && activeID != "" && !containsString(ids, activeID) {
				ids = append(ids, activeID)
			}
		}
		if len(ids) == 0 && !hasProjectModels && len(us.Models) == 0 && provider.Kind == codebox.ProviderLocal {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			probed, err := probeLocalModelServerFn(ctx, provider.BaseURL)
			cancel()
			if err == nil {
				ids = append(ids, probed...)
			}
		}
		if len(ids) == 0 {
			continue
		}
		models := make([]codebox.ProviderModelConfig, 0, len(ids))
		for _, id := range ids {
			ref := string(provider.Kind) + "/" + id
			config := codebox.ProviderModelConfig{ID: id, Name: id}
			if apiID := us.ProviderModelIDs[ref]; apiID != "" {
				config.ModelID = apiID
			}
			models = append(models, config)
		}
		baseURL := provider.BaseURL
		if provider.Kind == codebox.ProviderLocal {
			baseURL = codebox.LocalGuestBaseURL(provider.LocalPort)
		}
		out = append(out, codebox.ProviderOverlay{
			Kind:      string(provider.Kind),
			Name:      provider.Name,
			BaseURL:   baseURL,
			APIKeyEnv: provider.APIKeyEnv,
			Models:    models,
		})
	}
	return out
}

func canonicalAlbertModelRef(model string) string {
	for _, choice := range codebox.CuratedAlbertModels() {
		if model == "albert/"+choice.ID || model == choice.ID || model == choice.OpenCodeID || model == choice.Ref() {
			return choice.Ref()
		}
	}
	return model
}

func canonicalAlbertModelID(id string) string {
	for _, choice := range codebox.CuratedAlbertModels() {
		if id == choice.ID || id == choice.OpenCodeID || id == choice.Ref() || id == "albert/"+choice.ID {
			return choice.ID
		}
	}
	return id
}

func resolveEnabledAlbertModels(activeModels ...string) []codebox.AlbertModelConfig {
	return resolveEnabledAlbertModelsForProject("", activeModels...)
}

func resolveEnabledAlbertModelsForProject(projectRoot string, activeModels ...string) []codebox.AlbertModelConfig {
	for i, activeModel := range activeModels {
		activeModels[i] = canonicalAlbertModelRef(activeModel)
	}
	var ids []string
	addID := func(raw string) {
		id := canonicalAlbertModelID(raw)
		if id != "" && !containsString(ids, id) {
			ids = append(ids, id)
		}
	}
	projectModels := projectManifestModels(projectRoot)
	hasProjectModels := len(projectModels) > 0
	if hasProjectModels {
		for _, ref := range codebox.ProviderModelIDs(projectModels, codebox.ProviderAlbert) {
			addID(ref)
		}
	} else {
		var hasUserModels bool
		if path, err := codebox.UserSettingsPath(); err == nil {
			if settings, readErr := codebox.ReadUserSettings(codebox.DefaultFS, path); readErr == nil && len(settings.Models) > 0 {
				hasUserModels = true
				for _, ref := range codebox.ProviderModelIDs(settings.Models, codebox.ProviderAlbert) {
					addID(ref)
				}
			}
		}
		if !hasUserModels && len(ids) == 0 {
			// Expose all curated Albert models by default so OpenCode's /models
			// selector is not stuck on the two legacy embedded entries (#506).
			for _, choice := range codebox.CuratedAlbertModels() {
				addID(choice.ID)
			}
		}
	}
	var configured []codebox.AlbertModelConfig
	choices := codebox.CuratedAlbertModels()
	for _, id := range ids {
		found := false
		for _, choice := range choices {
			if id == choice.ID {
				configured = append(configured, choice.AlbertModelConfig())
				found = true
				break
			}
		}
		if !found {
			configured = append(configured, codebox.AlbertModelConfig{ID: id, Name: id})
		}
	}
	for _, activeModel := range activeModels {
		if !strings.HasPrefix(activeModel, "albert/") {
			continue
		}
		activeID := strings.TrimPrefix(activeModel, "albert/")
		activeConfigured := false
		for _, choice := range choices {
			if choice.Ref() == activeModel || "albert/"+choice.ID == activeModel || activeID == choice.ID || activeID == choice.OpenCodeID {
				activeConfigured = containsString(ids, choice.ID)
				if !activeConfigured {
					configured = append(configured, choice.AlbertModelConfig())
				}
				break
			}
		}
		for _, model := range configured {
			if model.ID == activeID {
				activeConfigured = true
			}
		}
		if !activeConfigured {
			configured = append(configured, codebox.AlbertModelConfig{ID: activeID, Name: activeID})
		}
	}
	return configured
}

// opencodeConfigReview surfaces managed-field conflicts between the overlay
// and the project's OpenCode configuration (D-001: OpenCode ignores unknown
// keys and never exposes a merge diff, so codebox must detect them). The
// overlay still wins (final merge), so the message says so.
func opencodeConfigReview(projectRoot string, overlay codebox.ManagedOverlay) (string, error) {
	cfgPath := codebox.FindProjectOpenCodeConfig(projectRoot)
	if cfgPath == "" {
		return "", nil
	}
	project, err := codebox.ParseProjectOpenCodeConfig(projectRoot, cfgPath)
	if err != nil {
		return "", err
	}
	conflicts := codebox.DetectOverlayConflicts(project, overlay)
	return codebox.FormatConflicts(conflicts), nil
}

// requireTrustedExecutionInputs blocks the launch when the project carries
// execution-relevant inputs that are unapproved or changed since approval:
// OpenCode project plugins and MCP commands, and Pi project extensions and
// settings. Read-only commands (stop, check, status, logs, shell on an
// already-running guest) are not gated here; only paths that start a
// runtime.
func requireTrustedExecutionInputs(projectRoot string) error {
	unapproved, err := codebox.DiscoverUnapprovedInputs(codebox.DefaultFS, codebox.DefaultStateDir(), projectRoot)
	if err != nil {
		return err
	}
	if len(unapproved) == 0 {
		return nil
	}
	if launchTrustTTYFn() {
		return approveLaunchInputs(projectRoot, unapproved)
	}
	var lines []string
	for _, u := range unapproved {
		lines = append(lines, fmt.Sprintf("  %s (%s)", u.Path, u.Reason))
	}
	return fmt.Errorf("ce projet déclare des entrées qui exécutent du code ou lancent des processus (greffons OpenCode et commandes MCP, extensions et réglages Pi), et elles ne sont pas approuvées pour leur contenu actuel :\n%s\n"+
		"Relisez-les, puis lancez 'codebox trust approve' pour enregistrer l'approbation du contenu actuel",
		strings.Join(lines, "\n"))
}

// configCmd implements `codebox config <subcommand>`. It is read-only: it
// resolves and explains the effective configuration without mutating the
// environment or writing any file. `explain` shows each managed field with
// its winning source (flags > CODEBOX_* env > project > user > default),
// secrets never included.
func configCmd(parsed parsedArgs) (int, error) {
	args := parsed.configArgs
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage : codebox config explain")
		return 2, nil
	}
	switch args[0] {
	case "explain":
		return configExplainCmd(parsed)
	default:
		return 2, fmt.Errorf("Commande config inconnue : %s (attendu explain)", args[0])
	}
}

// configExplainCmd resolves the managed fields and prints them with
// provenance. The legacy environment variables (RUNTIME, ISOLATION, ...) are
// NOT part of the new resolution: explain reports the new-path view only,
// so the two paths cannot be confused during the deprecation interval.
// Invocation flags are the highest-precedence source and are passed through
// from parseArgs, so `codebox --agent-vm config explain` reports the flag.
func configExplainCmd(parsed parsedArgs) (int, error) {
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		return 0, err
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		return 0, err
	}
	user := map[string]string{}
	if us.DefaultRuntime != "" {
		user["runtime"] = us.DefaultRuntime
	}
	if us.DefaultIsolation != "" {
		user["isolation"] = us.DefaultIsolation
	}
	if us.DefaultModel != "" {
		user["model"] = us.DefaultModel
	}
	if us.CredentialRef != "" {
		user["credential_ref"] = us.CredentialRef
	}
	flag := map[string]string{}
	if parsed.runtime != "" {
		flag["runtime"] = parsed.runtime
	}
	if parsed.isolation != "" {
		flag["isolation"] = parsed.isolation
	}
	env := codebox.EnvSettings(os.LookupEnv)
	cwd, _ := os.Getwd()
	proj := map[string]string{}
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(cwd))
	if err == nil {
		// Field presence is preserved even for explicit empty strings: an
		// empty project value means "turn this field off", which must win
		// over a lower-precedence user value.
		proj["runtime"] = pm.Runtime
		proj["isolation"] = pm.Isolation
		proj["model"] = pm.Model
		proj["credential_ref"] = pm.CredentialRef
		if pm.CPUs > 0 {
			proj["cpus"] = fmt.Sprintf("%d", pm.CPUs)
		}
		if pm.MemoryMB > 0 {
			proj["memory_mb"] = fmt.Sprintf("%d", pm.MemoryMB)
		}
	} else if !os.IsNotExist(err) {
		// A present-but-invalid manifest is a configuration problem, not an
		// absent one: report it rather than silently showing defaults.
		return 0, err
	}
	entries := codebox.Explain(codebox.Settings{
		Flag:    flag,
		Env:     env,
		Project: proj,
		User:    user,
	})
	fmt.Print(codebox.FormatExplain(entries))
	return 0, nil
}

var launchAlbertKeyCheckFn = codebox.CheckLaunchAlbertKey

func attachCmd(d *codebox.Dispatcher, cfg codebox.Config, rt codebox.Runtime, instance, projectRoot string, overlay codebox.ManagedOverlay) (int, error) {
	b, err := d.Backend(rt)
	if err != nil {
		return 0, err
	}
	ctx := context.Background()
	if cfg.Isolation != codebox.IsolationFull {
		if err := codebox.ValidateOpenCodeBackend(cfg); err != nil {
			return 0, err
		}
		help, err := codebox.OpenCodeHelp(ctx, "--help")
		if err != nil || !strings.Contains(help, "--server") {
			return 0, fmt.Errorf("OpenCode v2 est requis sur le poste ; installez-le avec 'npm install -g @opencode/cli@%s'", codebox.OpenCodeVersion)
		}
	}
	if err := d.Prepare(ctx, rt); err != nil {
		return 0, err
	}
	// Reconcile when the backend supports it (P07): an existing instance
	// gets its configuration classified and an interrupted apply resumed,
	// instead of a blind start. This must run before rejecting a revoked
	// Albert key so any pending secret-approval revocation on an existing
	// sandbox is still applied (#520).
	if err := startWithLaunchReport(ctx, d, b); err != nil {
		var recreateErr *codebox.ErrRecreateNeeded
		if msb, ok := b.(*codebox.MicrosandboxRuntime); ok && errors.As(err, &recreateErr) && attachIsTTYFn() {
			if code, rerr := handleInteractiveRecreateOnLaunch(ctx, d, msb, cfg, instance, projectRoot, recreateErr); rerr != nil {
				return code, rerr
			}
		} else {
			return 0, err
		}
	}
	if err := launchAlbertKeyCheckFn(ctx, cfg, overlay.EffectiveOverlay().Model); err != nil {
		return 1, err
	}
	if msb, ok := b.(*codebox.MicrosandboxRuntime); ok {
		if diag := msb.CheckGuestDNS(ctx); diag != nil {
			return 1, diag
		}
	}
	if cfg.Isolation == codebox.IsolationFull {
		// The whole agent lives in the guest: no host opencode preflight, no
		// health endpoint, no attach. The host is only a terminal passthrough.
		started := launchNowFn()
		agentErr := b.RunAgent(ctx)
		code := exitCodeOf(agentErr)
		reportEarlyAgentExit(ctx, b, started)
		exitScreen(ctx, d, cfg, rt, instance)
		return code, agentErr
	}
	endpoint, err := b.Endpoint(ctx)
	if err != nil {
		return 0, err
	}
	// A typo in CODEBOX_START_TIMEOUT must not block commands that never start
	// a runtime, so it is validated only here, where it is actually read.
	if cfg.StartTimeoutErr != nil {
		return 0, cfg.StartTimeoutErr
	}
	// Fail before starting a runtime rather than after, when the TUI cannot open.
	if _, err := exec.LookPath("opencode"); err != nil {
		return 0, fmt.Errorf("la CLI 'opencode' est requise pour attacher l'interface mais est introuvable dans le PATH ; installez-la avec 'npm install -g @opencode/cli@%s'", codebox.OpenCodeVersion)
	}
	// Microsandbox's launch report has already waited before saving its timing.
	if d.Launch == nil {
		fmt.Fprintln(os.Stderr, "Préparation de l'agent…")
		health := codebox.DefaultHealthConfig()
		health.Deadline = cfg.StartTimeout
		health.Progress = os.Stderr
		if err := codebox.WaitHealthy(ctx, endpoint, cfg.Username, cfg.Password, health, nil); err != nil {
			return 0, fmt.Errorf("%w\n  Lancez 'codebox logs --%s' pour voir la cause, ou 'codebox restart --%s' pour la recréer.", err, rt, rt)
		}
	}

	hasSessions, sessionErr := codebox.OpenCodeRemoteHasSessions(ctx, endpoint, cfg.Username, cfg.Password)
	var help string
	var helpErr error
	if sessionErr == nil && hasSessions {
		help, helpErr = codebox.OpenCodeHelp(ctx, "--help")
	}
	resumeArgs, warn := codebox.OpenCodeResumeArgs(hasSessions, sessionErr, help, helpErr)
	if warn {
		if d.Launch != nil && d.Launch.Terminal {
			d.Launch.AddWarning("reprise automatique indisponible ; les sessions restent accessibles dans OpenCode")
		} else {
			codebox.WarnOpenCodeResumeUnavailable("sur le poste")
		}
	}
	printLaunchReport(d.Launch)
	started := launchNowFn()
	attachErr := codebox.RunInteractiveEnv(codebox.OpenCodeClientEnv(cfg.Password), "opencode", openCodeAttachArgs(endpoint, resumeArgs)...)
	code := exitCodeOf(attachErr)
	reportEarlyAgentExit(ctx, b, started)
	exitScreen(ctx, d, cfg, rt, instance)
	return code, attachErr
}

// agentEarlyExitWindow is how soon after its start an agent exit is treated
// as a failure to start rather than a session the user closed (#764).
const agentEarlyExitWindow = 5 * time.Second

// agentEarlyExitLogLines is how many log lines an early exit shows.
const agentEarlyExitLogLines = 10

// reportEarlyAgentExit prints the end of the agent log when the agent exited
// right after its start, so the cause is visible without a second command.
func reportEarlyAgentExit(ctx context.Context, b codebox.Backend, started time.Time) {
	if launchNowFn().Sub(started) >= agentEarlyExitWindow {
		return
	}
	fmt.Fprintln(os.Stderr, "\nL'agent s'est arrêté juste après son démarrage.")
	if t, ok := b.(interface {
		LogTail(context.Context, int) (string, error)
	}); ok {
		if tail, err := t.LogTail(ctx, agentEarlyExitLogLines); err == nil && strings.TrimSpace(tail) != "" {
			fmt.Fprintln(os.Stderr, "Dernières lignes de son journal :")
			fmt.Fprintln(os.Stderr, tail)
		}
	}
	fmt.Fprintln(os.Stderr, "Journal complet : codebox logs")
}

// openCodeAttachArgs keeps the host-TUI backend path consistent with the
// guest TUI paths: resume the latest conversation, while leaving /new
// available inside OpenCode to start a fresh one.
func openCodeAttachArgs(endpoint string, resumeArgs []string) []string {
	args := []string{"--server", endpoint}
	return append(args, resumeArgs...)
}

func lifecycleCmd(d *codebox.Dispatcher, rt codebox.Runtime, action string, follow bool) (int, error) {
	b, err := d.Backend(rt)
	if err != nil {
		return 0, err
	}
	ctx := context.Background()

	// start and restart refuse to run while another runtime's instance is
	// active. recreate has its own path (recreateCmd), which prepares after
	// the confirmation.
	if action == "start" || action == "restart" {
		if err := d.Prepare(ctx, rt); err != nil {
			return 0, err
		}
	}

	switch action {
	case "start":
		err = startWithLaunchReport(ctx, d, b)
	case "restart":
		// restart is non-destructive (P07): it stops and starts the existing
		// instance, preserving disk and guest state.
		err = b.Restart(ctx)
	case "clean":
		// The sandbox goes first; its state only once that succeeded, so a
		// failed removal never leaves a live sandbox without its journal.
		// Recreate also calls Clean but must keep the state, so the purge
		// lives here and not in the backend.
		err = b.Clean(ctx)
		if err == nil && rt == codebox.RuntimeMicrosandbox {
			err = cleanInstanceState(b)
		}
	case "doctor":
		err = b.Doctor(ctx)
	case "logs":
		err = b.Logs(ctx, follow)
	case "shell":
		err = b.Shell()
	default:
		err = fmt.Errorf("action non prise en charge %q", action)
	}
	if err == nil && action == "restart" {
		err = d.WaitLaunchReady(ctx, b)
	}
	if err == nil && (action == "start" || action == "restart") {
		printLaunchReport(d.Launch)
	}
	return 0, err
}

// attachIsTTYFn gates interactive launch-time recreate recovery so tests can
// drive both TTY and non-TTY branches without a real terminal.
var attachIsTTYFn = isTTY

// confirmStopConflictFn asks whether to stop conflicting running instances
// before launching the current project (#562). Uses Huh in interactive
// terminals and falls back to a plain-text prompt when --no-color is set.
var confirmStopConflictFn = func(title, description string) (bool, error) {
	if wizardHuhFn() {
		return huhConfirm(title, description, false)
	}
	fmt.Fprintln(os.Stderr, description)
	fmt.Fprintf(os.Stderr, "%s (o/N) ", title)
	reply, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(reply)) {
	case "o", "oui", "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// launchRecreateScreen is the one explain-before-destroy screen shown at
// launch when the sandbox must be recreated (#507): it names the exact
// creation-fixed change and warns about unrecovered guest work, so the cause
// is printed once instead of twice.
type launchRecreateScreen struct {
	Title       string
	Description string
	Note        string
	// Prompt is the plain-text (--no-color) question.
	Prompt string
}

// newLaunchRecreateScreen builds the screen for a given recreate cause and
// the number of guest files not yet applied to the host folder. unapplied is
// -1 when the count could not be checked.
func newLaunchRecreateScreen(reason string, unapplied int) launchRecreateScreen {
	s := launchRecreateScreen{
		Title: "Recréer la sandbox maintenant ?",
		Description: "Changement : " + reason + ".\n" +
			"La recréation supprime les sessions de l'agent et les outils installés dans la sandbox, puis relance l'agent.",
		Prompt: "Recréer la sandbox et démarrer l'agent ?",
	}
	switch {
	case unapplied > 0:
		s.Note = fmt.Sprintf("Attention : %d fichier(s) modifié(s) dans la sandbox ne sont pas encore dans votre dossier et seront perdus. Pour les garder, répondez Non puis lancez : codebox workspace apply", unapplied)
	case unapplied < 0:
		s.Note = "Impossible de vérifier les modifications de la sandbox : elles peuvent être perdues. Pour les garder, répondez Non puis lancez : codebox workspace apply"
	}
	return s
}

// render lays the screen out line by line for the plain-text (--no-color)
// path. The note is printed before the prompt, which must read last.
func (s launchRecreateScreen) render() string {
	var b strings.Builder
	fmt.Fprintln(&b, s.Title)
	fmt.Fprintln(&b, s.Description)
	b.WriteString("Oui / Non")
	if s.Note != "" {
		fmt.Fprintf(&b, "\n%s", s.Note)
	}
	return b.String()
}

// ask shows the screen as a form and returns the answer. The y/n shortcuts
// are off: one stray byte already waiting on the terminal (a "y" left by a
// previous program) answered "Oui" before the screen was even drawn and
// recreated the sandbox silently (#765). Only ←/→ then Entrée answer, and
// Entrée alone keeps "Non".
func (s launchRecreateScreen) ask(in io.Reader, out io.Writer) (bool, error) {
	var confirmed bool
	fields := []huh.Field{
		huh.NewConfirm().
			Title(s.Title).
			Description(s.Description).
			Affirmative("Oui").
			Negative("Non").
			Value(&confirmed),
	}
	if s.Note != "" {
		// Notes are non-interactive (skip), so focus stays on the buttons
		// and the note renders below Oui / Non.
		fields = append(fields, huh.NewNote().Description(s.Note))
	}
	keys := frenchKeyMap()
	keys.Confirm.Accept.SetEnabled(false)
	keys.Confirm.Reject.SetEnabled(false)
	form := huh.NewForm(huh.NewGroup(fields...)).WithTheme(codeboxTheme{}).WithKeyMap(keys).
		WithProgramOptions(tea.WithOutput(out)).WithInput(in) // WithProgramOptions replaces earlier options: it goes first
	if err := form.Run(); err != nil {
		return false, err
	}
	return confirmed, nil
}

// confirmLaunchRecreateFn asks one yes/no confirmation before recreating a
// sandbox during `codebox` launch (#507). Tests replace this seam.
var confirmLaunchRecreateFn = func(s launchRecreateScreen) (bool, error) {
	if wizardHuhFn() {
		return s.ask(os.Stdin, os.Stdout)
	}
	fmt.Fprintln(os.Stderr, s.render())
	fmt.Fprintf(os.Stderr, "%s (o/N) ", s.Prompt)
	reply, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(reply)) {
	case "o", "oui", "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// launchRecreateBackupPath returns a unique per-attempt patch path in host
// state so repeated recreations never overwrite an earlier unapplied backup
// (#507).
func launchRecreateBackupPath(stateDir, instance string) string {
	stamp := launchNowFn().UTC().Format("20060102-150405.000000000")
	return filepath.Join(codebox.InstanceStateDir(stateDir, instance), fmt.Sprintf("recreate-backup-%s.patch", stamp))
}

// launchRecreateRecoverFn and launchRecreateRunFn are test seams so cmd/codebox
// unit tests can exercise handleInteractiveRecreateOnLaunch without touching a
// real Microsandbox SDK client or host state (#507).
//
// launchRecreateRecoverFn returns the number of guest files still not applied
// to the host folder after the automatic backup and reviewed apply, or -1
// when the sandbox could not be recovered or the count could not be checked:
// the confirm screen then warns that changes may be lost.
var launchRecreateRecoverFn = func(ctx context.Context, msb *codebox.MicrosandboxRuntime, cfg codebox.Config, instance string) int {
	// 'codebox recreate' can target a sandbox that does not exist yet:
	// there is nothing to back up then, and nothing to warn about.
	if exists, err := msb.Exists(ctx); err == nil && !exists {
		return 0
	}
	if err := msb.Recover(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Sauvegarde automatique impossible avant recréation : %v\n", err)
		return -1
	}
	if status, serr := msb.GuestBranchStatus(ctx); serr == nil {
		if line := guestBranchLine(status); line != "" {
			fmt.Fprintln(os.Stderr, line)
		}
	}
	if warning, werr := msb.GuestRecoveryWarning(ctx); werr == nil && warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}
	unrecovered, uerr := codebox.UnrecoveredGuestChanges(ctx, msb)
	if uerr != nil {
		fmt.Fprintf(os.Stderr, "Impossible de vérifier les modifications de la sandbox : %v\n", uerr)
		return -1
	}
	if len(unrecovered) == 0 {
		return 0
	}
	backupTarget := launchRecreateBackupPath(codebox.DefaultStateDir(), instance)
	if patchPath, perr := codebox.BackupGuestChangesForRecreate(ctx, msb, cfg.WorkspaceDir, unrecovered, backupTarget); perr != nil {
		fmt.Fprintf(os.Stderr, "Sauvegarde automatique du patch impossible : %v\n", perr)
	} else if patchPath != "" {
		fmt.Fprintf(os.Stderr, "Sauvegarde automatique enregistrée : %s\n", patchPath)
	}
	if _, aerr := runWorkspaceApply(msb, cfg.WorkspaceDir, instance, false); aerr != nil {
		fmt.Fprintf(os.Stderr, "La récupération dans votre dossier a échoué : %v (le patch de sauvegarde reste disponible).\n", aerr)
	}
	// Files the user just applied are not lost: recount so the note only
	// names what still needs the workspace apply command.
	if remaining, rerr := codebox.UnrecoveredGuestChanges(ctx, msb); rerr == nil {
		return len(remaining)
	}
	return len(unrecovered)
}

var launchRecreateRunFn = func(ctx context.Context, b codebox.Backend) error {
	return b.Recreate(ctx)
}

// launchRecreateReadyFn waits for the recreated sandbox to be ready. It is a
// test seam so tests do not wait on the real guest toolchain (#755).
var launchRecreateReadyFn = func(ctx context.Context, d *codebox.Dispatcher, b codebox.Backend) error {
	return d.WaitLaunchReady(ctx, b)
}

// handleInteractiveRecreateOnLaunch is the launch-time entry to
// confirmAndRecreate: the cause is the creation-fixed change the reconcile
// refused to apply in place (#507).
func handleInteractiveRecreateOnLaunch(ctx context.Context, d *codebox.Dispatcher, msb *codebox.MicrosandboxRuntime, cfg codebox.Config, instance, projectRoot string, recreateErr *codebox.ErrRecreateNeeded) (int, error) {
	return confirmAndRecreate(ctx, d, msb, codebox.RuntimeMicrosandbox, cfg, instance, projectRoot, recreateErr.Reason, true)
}

// confirmAndRecreate is the single path to a sandbox recreation (#765): the
// launch after a configuration change and the explicit 'codebox recreate'
// both go through it. On Microsandbox it saves any unrecovered
// sealed-workspace work to a unique host-state patch (and offers reviewed
// workspace apply), revalidates execution-input trust in case recovery wrote
// or changed plugins/extensions/MCP commands, then asks one yes/no
// confirmation that names the cause and what is deleted, and only then
// recreates the sandbox. Callers must only reach it on a terminal.
// fromLaunch says whether the agent starts right after the recreation; the
// explicit command without a project folder has no checkout to back up into.
func confirmAndRecreate(ctx context.Context, d *codebox.Dispatcher, b codebox.Backend, rt codebox.Runtime, cfg codebox.Config, instance, projectRoot, reason string, fromLaunch bool) (int, error) {
	msb, isMSB := b.(*codebox.MicrosandboxRuntime)
	unapplied := 0
	if isMSB && (fromLaunch || projectRoot != "") {
		// Automatically inspect and back up sealed-workspace work before
		// asking for recreate confirmation. Never write directly into the
		// host checkout without review: automatic backup writes a 0600 patch
		// to a unique path in host state, and applying into the checkout goes
		// through the existing reviewed apply flow.
		unapplied = launchRecreateRecoverFn(ctx, msb, cfg, instance)

		// Recovery may have applied new or modified execution inputs
		// (.opencode plugins, opencode.json MCP commands, .pi
		// extensions/settings) into the host checkout after the initial
		// launch trust check ran. Re-run the trust gate before confirming
		// recreation or launching the agent.
		trustRoots := []string{}
		if root := strings.TrimSpace(projectRoot); root != "" {
			trustRoots = append(trustRoots, filepath.Clean(root))
		}
		if ws := strings.TrimSpace(cfg.WorkspaceDir); ws != "" {
			cleanWS := filepath.Clean(ws)
			if len(trustRoots) == 0 || trustRoots[0] != cleanWS {
				trustRoots = append(trustRoots, cleanWS)
			}
		}
		for _, root := range trustRoots {
			if err := requireTrustedExecutionInputs(root); err != nil {
				return 1, err
			}
		}
	}

	screen := newLaunchRecreateScreen(reason, unapplied)
	if !fromLaunch {
		screen.Description = "Changement : " + reason + ".\n" +
			"La recréation supprime les sessions de l'agent et les outils installés dans la sandbox."
		screen.Prompt = "Recréer la sandbox ?"
	}
	confirmed, err := confirmLaunchRecreateFn(screen)
	if err != nil {
		return 1, err
	}
	if !confirmed {
		return 1, fmt.Errorf("recréation annulée ; rien n'a été détruit")
	}
	if err := d.PrepareForRecreate(ctx, rt); err != nil {
		return 1, err
	}
	begun := launchNowFn()
	if err := launchRecreateRunFn(ctx, b); err != nil {
		return 1, err
	}
	if err := launchRecreateReadyFn(ctx, d, b); err != nil {
		return 1, err
	}
	if d.Launch != nil {
		d.Launch.Observe(launchNowFn().Sub(begun))
		if isMSB {
			d.RecordLaunchSkills()
			d.Launch.RecordMCP(msb.OpenCodeOverlay.MCPConnectors)
		}
	}
	// No checklist print here: the launch's agent step prints it once
	// (#755), and recreateCmd prints its own.
	return 0, nil
}

// recreateIsTTYFn gates the explicit 'codebox recreate' so tests can drive
// both the terminal and the non-terminal branch.
var recreateIsTTYFn = isTTY

// recreateCmd is the explicit destructive rebuild. It goes through the same
// confirm screen and automatic backup as a launch-time recreation; on a
// non-TTY (CI, scripts) it refuses rather than destroying silently.
func recreateCmd(d *codebox.Dispatcher, cfg codebox.Config, rt codebox.Runtime, instance, projectRoot string) (int, error) {
	if !recreateIsTTYFn() {
		return 1, fmt.Errorf("recreate est destructeur et exige une confirmation interactive ; lancez 'codebox clean --%s' puis 'codebox start --%s' si vous voulez vraiment recréer", rt, rt)
	}
	b, err := d.Backend(rt)
	if err != nil {
		return 0, err
	}
	code, err := confirmAndRecreate(context.Background(), d, b, rt, cfg, instance, projectRoot, "recréation demandée avec 'codebox recreate'", false)
	if err != nil {
		return code, err
	}
	printLaunchReport(d.Launch)
	fmt.Println("Lancez 'codebox' pour démarrer l'agent.")
	return 0, nil
}

var launchNowFn = time.Now

func startWithLaunchReport(ctx context.Context, d *codebox.Dispatcher, b codebox.Backend) error {
	if d.Launch != nil && d.Launch.Terminal {
		fmt.Fprintf(os.Stderr, "Démarrage de la sandbox pour %s…\n", d.Launch.ProjectName)
	}
	begun := launchNowFn()
	if err := codebox.StartOrReconcile(ctx, b); err != nil {
		return err
	}
	if err := d.WaitLaunchReady(ctx, b); err != nil {
		return err
	}
	d.Launch.Observe(launchNowFn().Sub(begun))
	if m, ok := b.(*codebox.MicrosandboxRuntime); ok && d.Launch != nil {
		d.RecordLaunchSkills()
		d.Launch.RecordMCP(m.OpenCodeOverlay.MCPConnectors)
	}
	return nil
}

func printLaunchReport(launch *codebox.LaunchUX) {
	if launch == nil || !launch.Terminal {
		return
	}
	for _, line := range launch.Checklist() {
		fmt.Fprintln(os.Stderr, line)
	}
}

// isTTY reports whether stdin can actually carry an interactive answer.
//
// A character device is not sufficient: /dev/null is one, and
// `something < /dev/null` is exactly how a script says "never wait on input".
// Reporting it as a terminal made the non-interactive paths take the
// interactive branch, which ranges from a confusing failure to silently
// accepting a default the caller meant to be asked about.
func isTTY() bool {
	return isTTYFile(os.Stdin)
}

func isTTYFile(file *os.File) bool {
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if devNull, err := os.Open(os.DevNull); err == nil {
		defer func() { _ = devNull.Close() }()
		if nullInfo, err := devNull.Stat(); err == nil && os.SameFile(info, nullInfo) {
			return false
		}
	}
	return true
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 1
}

func usage() {
	fmt.Println(`codebox — un agent de code IA dans une sandbox isolée, sur votre poste

codebox fait travailler un agent de code IA, OpenCode ou Pi, dans une machine
virtuelle isolée (la sandbox). L'agent travaille sur une copie de votre projet,
sans vos secrets, et rien ne change dans votre dossier sans votre accord.

Usage :
  codebox [commande] [options]

Au quotidien :
  codebox    Démarrer la sandbox et ouvrir l'agent dans le terminal. Au
             premier lancement, codebox configure d'abord le projet.
  init       Configurer le projet en trois étapes : provider et clé, modèles,
             skills. Voir 'codebox init --help'.
  workspace  Récupérer le travail de l'agent : 'workspace apply' montre les
             fichiers modifiés et les copie dans votre dossier après relecture ;
             'workspace export' les fournit sous forme de patch à relire.
             Autres sous-commandes : status, sync, allow, deny, recover.
  logs       Afficher les journaux de la sandbox (logs --follow pour les suivre)
  stop       Arrêter la sandbox du projet (stop --all pour toutes les sandbox)
  start      Démarrer la sandbox sans ouvrir l'agent
  restart    Redémarrer la sandbox du projet, sans rien effacer
  doctor     Vérifier que l'installation fonctionne
  check      Vérifier que la sandbox répond et que la connexion à Albert API marche
  auth       Gérer les clés d'API du poste (add, status, remove)
  version    Afficher la version
  help       Afficher cette aide

Options de lancement :
  --harness <opencode|pi>  agent à lancer : OpenCode (par défaut) ou Pi
  --browser                ajouter un navigateur de test que l'agent pilote pour
                           vérifier une application web (OpenCode, sandbox
                           Microsandbox)
  --no-browser             retirer le navigateur de test

Ces options sont mémorisées pour le projet : un simple codebox les réutilise.

Options avancées :
  recreate   Reconstruire la sandbox de zéro (efface son contenu ; demande
             confirmation)
  clean      Supprimer la sandbox et son état local
  shell      Ouvrir un shell dans la sandbox
  config     Afficher la configuration gérée (config explain)
  bindings   Approuver ou révoquer les accès optionnels de ce projet à des
             identifiants (list, approve, revoke)
  trust      Approuver les fichiers du projet exécutés au lancement (status,
             approve)
  acp        Relier un éditeur, comme VS Code, à l'agent de la sandbox
  --runtime <microsandbox|agent-vm>  sandbox utilisée : Microsandbox (par
             défaut) ou agent-vm ; raccourcis : --microsandbox, --agent-vm.
             agent-vm partage le dossier et la clé d'API avec la sandbox et
             demande une confirmation explicite (docs/runtime-agent-vm.md).
  --isolation <full|backend>  full (par défaut) : tout l'agent tourne dans la
             sandbox ; backend : l'interface de l'agent tourne sur le poste.
  --network <strict|registries|open>  accès réseau de la sandbox pour cette
             session : strict (par défaut), registries (registres de paquets
             en plus) ou open (Internet public).
  Variables RUNTIME et ISOLATION : mêmes choix que --runtime et --isolation
  quand l'option n'est pas fournie. Un .env du projet n'est jamais chargé.`)
}

// applyProjectSandboxResources applies the project manifest's guest sizing.
//
// Precedence follows the configuration contract (#29): an exported variable
// beats the project manifest, which beats the built-in default. The manifest
// is where the project setup records the answer to "how much machine does this
// project get", so a value written there must actually size the guest — a
// recorded setting nothing reads is worse than not asking.
func applyProjectSandboxResources(cfg codebox.Config, projectRoot string) (codebox.Config, error) {
	pm, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot))
	if err != nil {
		// A missing manifest is the normal zero-flag state. A present but
		// unreadable one is reported by the paths that own that decision.
		return cfg, nil
	}
	cfg.Ports = append([]codebox.PortMapping(nil), pm.Ports...)
	cfg.PortsConfigured = pm.PortsConfigured || pm.Ports != nil
	if cfg.PortsConfigured {
		if err := codebox.ValidatePortMappings(cfg.Ports); err != nil {
			return cfg, fmt.Errorf("correspondance de ports du projet invalide : %w", err)
		}
	}
	// Zero means "not set in the manifest", which is the common case. Any
	// other out-of-range value — negative, or above what the runtime can
	// carry — is reported rather than ignored: a hand-edited manifest should
	// fail loudly on both sides of the range, not just above it.
	if value, set := os.LookupEnv("CODEBOX_CPUS"); !set || value == "" {
		switch {
		case pm.CPUs == 0:
		case pm.CPUs < 0 || pm.CPUs > codebox.MaxSandboxCPUs:
			return cfg, fmt.Errorf("le manifeste du projet demande %d processeurs ; le runtime de la sandbox accepte 1 à %d", pm.CPUs, codebox.MaxSandboxCPUs)
		default:
			cfg.CPUs = pm.CPUs
		}
	}
	if value, set := os.LookupEnv("CODEBOX_MEMORY_MB"); !set || value == "" {
		switch {
		case pm.MemoryMB == 0:
		case pm.MemoryMB < 0 || pm.MemoryMB > codebox.MaxSandboxMemoryMB:
			return cfg, fmt.Errorf("le manifeste du projet demande %d MiB ; le runtime de la sandbox accepte 1 à %d", pm.MemoryMB, codebox.MaxSandboxMemoryMB)
		default:
			cfg.MemoryMB = pm.MemoryMB
		}
	}
	return cfg, nil
}

// enforceHostResourceLimits ensures the effective guest request, after env
// and manifest precedence have been applied, stays within detected host
// capacity. Only implicit built-in defaults are reduced automatically;
// explicit project or environment choices fail above the hard ceiling.
func enforceHostResourceLimits(cfg codebox.Config, projectRoot string, reports ...*codebox.LaunchUX) (codebox.Config, error) {
	host, err := detectHostResourcesFn()
	if err != nil {
		return cfg, fmt.Errorf("impossible de déterminer la capacité CPU et mémoire du poste ; impossible d'appliquer la limite de ressources de la sandbox : %v", err)
	}
	if host.CPUs <= 0 || host.MemoryMB <= 0 {
		return cfg, fmt.Errorf("la détection des ressources du poste a renvoyé une capacité CPU ou mémoire incomplète ; impossible d'appliquer la limite de ressources de la sandbox")
	}
	pm, manifestErr := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(projectRoot))
	manifestPresent := manifestErr == nil
	if manifestErr != nil && !os.IsNotExist(manifestErr) {
		return cfg, fmt.Errorf("impossible d'inspecter les réglages de ressources du projet : %w", manifestErr)
	}
	cpuExplicit := false
	if value, ok := os.LookupEnv("CODEBOX_CPUS"); ok && value != "" {
		cpuExplicit = true
	} else if manifestPresent && pm.CPUs != 0 {
		cpuExplicit = true
	}
	memoryExplicit := false
	if value, ok := os.LookupEnv("CODEBOX_MEMORY_MB"); ok && value != "" {
		memoryExplicit = true
	} else if manifestPresent && pm.MemoryMB != 0 {
		memoryExplicit = true
	}
	maxCPUs := codebox.MaxGuestCPUs(host.CPUs)
	maxMemoryMB := codebox.MaxGuestMemoryMB(host.MemoryMB)
	if maxCPUs < 1 {
		return cfg, fmt.Errorf("la détection des ressources du poste ne signale aucun processeur logique disponible pour la sandbox")
	}
	if maxMemoryMB < 1 {
		return cfg, fmt.Errorf("la mémoire du poste est trop faible pour allouer la mémoire de la sandbox")
	}
	if !cpuExplicit && cfg.CPUs > codebox.RecommendedDefaultGuestCPUs(host.CPUs) {
		cfg.CPUs = codebox.RecommendedDefaultGuestCPUs(host.CPUs)
	}
	if !memoryExplicit && cfg.MemoryMB > codebox.RecommendedDefaultGuestMemoryMB(host.MemoryMB) {
		cfg.MemoryMB = codebox.RecommendedDefaultGuestMemoryMB(host.MemoryMB)
	}
	if err := codebox.ValidateGuestResources(host, cfg.CPUs, cfg.MemoryMB); err != nil {
		return cfg, err
	}
	for _, warning := range codebox.GuestResourceWarnings(host, cfg.CPUs, cfg.MemoryMB) {
		if len(reports) > 0 && reports[0] != nil && reports[0].Terminal {
			reports[0].AddWarning("ressources du poste limitées ; détail : codebox doctor")
		} else {
			fmt.Fprintf(os.Stderr, "Attention : %s\n", warning)
		}
	}
	return cfg, nil
}
