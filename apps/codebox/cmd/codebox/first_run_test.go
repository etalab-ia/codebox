package main

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

func stubCombinedRunEnvironment(t *testing.T, completed bool) (stateDir string, forms *[]string, initOpts *initOptions) {
	t.Helper()
	stateDir, _ = setupTestEnv(t)
	rootCompleted := setupCompletedFn
	setupCompletedFn = func() (bool, error) { return completed, nil }
	preflight := setupPreflightFn
	setupPreflightFn = func(context.Context) codebox.SetupPreflight {
		return codebox.SetupPreflight{Platform: "test/arch", VirtualizationOK: true}
	}
	credentialPresent := setupCredentialPresentFn
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool { return true }
	identity := hostGitIdentityFn
	hostGitIdentityFn = func() (string, string) { return "Test User", "test@example.test" }
	wizard := wizardHuhFn
	wizardHuhFn = func() bool { return true }
	albertCatalogue := setupModelCatalogueFn
	setupModelCatalogueFn = func() (codebox.Catalogue, bool, error) {
		cat := codebox.Catalogue{}
		for _, choice := range codebox.CuratedAlbertModels() {
			cat.Models = append(cat.Models, codebox.CatalogueModel{ID: choice.ID, Type: "text-generation"})
		}
		return cat, true, nil
	}
	run := huhRun
	forms = &[]string{}
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		*forms = append(*forms, ansi.Strip(form.View()))
		return nil
	}
	initRun := combinedFirstRunInitFn
	initOpts = &initOptions{}
	combinedFirstRunInitFn = func(opts initOptions, _ *bufio.Reader, _ bool) (int, error) {
		*initOpts = opts
		return 0, nil
	}
	t.Cleanup(func() {
		setupCompletedFn = rootCompleted
		setupPreflightFn = preflight
		setupCredentialPresentFn = credentialPresent
		hostGitIdentityFn = identity
		wizardHuhFn = wizard
		setupModelCatalogueFn = albertCatalogue
		huhRun = run
		combinedFirstRunInitFn = initRun
	})
	return stateDir, forms, initOpts
}

func TestCombinedFirstRunAsksThreeSteps(t *testing.T) {
	root := initTestProject(t)
	stateDir, forms, initOpts := stubCombinedRunEnvironment(t, false)
	origInit, origDetect := combinedFirstRunInitFn, detectLocalModelServersFn
	origHost := detectHostResourcesFn
	origGitHub, origWarn, origSkills := githubInitProbeFn, catalogueModelWarningFn, projectSkillCatalogueFn
	t.Cleanup(func() {
		combinedFirstRunInitFn, detectLocalModelServersFn = origInit, origDetect
		detectHostResourcesFn = origHost
		githubInitProbeFn, catalogueModelWarningFn, projectSkillCatalogueFn = origGitHub, origWarn, origSkills
	})
	combinedFirstRunInitFn = func(opts initOptions, in *bufio.Reader, fromFirstRun bool) (int, error) {
		*initOpts = opts
		return initRun(opts, in, fromFirstRun)
	}
	detectLocalModelServersFn = func(context.Context, *http.Client) []codebox.LocalServerCandidate { return nil }
	detectHostResourcesFn = func() (codebox.HostResources, error) { return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil }
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
	catalogueModelWarningFn = func(string, string) (string, error) { return "", nil }
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) { return initSkillFixtureCatalogue(), nil }

	var code int
	var err error
	stdout := captureStdout(t, func() {
		code, err = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if err != nil || code != 0 {
		t.Fatalf("combined first run = %d, %v", code, err)
	}
	all := strings.Join(*forms, "\n---\n")
	// The skills field title is cropped out of the 30-row test frame, so the
	// skills screen is identified by its source URL; its [3/3] counter is
	// asserted on the printed summary and in TestInitStepPrefixCounters.
	for _, want := range []string{"[1/3] Provider et clé", "[2/3] Sélection des modèles à utiliser", "etalab-ia/skills"} {
		if !strings.Contains(all, want) {
			t.Errorf("form titles missing %q, forms=%v", want, *forms)
		}
	}
	for _, want := range []string{"[1/3] Providers :", "[2/3] Modèles :", "[3/3] Skills :"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if counter := regexp.MustCompile(`\[[0-9]+/6\b`); counter.MatchString(all) || counter.MatchString(stdout) {
		t.Fatalf("a legacy [n/6] step counter is still shown:\nforms=%v\nstdout=%s", *forms, stdout)
	}
	for _, form := range *forms {
		if strings.Contains(form, "Bienvenue") {
			t.Fatalf("first-run must not show a welcome screen:\n%s", form)
		}
	}
	if !initOpts.Combined || !initOpts.Set["providers"] || len(initOpts.Providers) != 1 || initOpts.Providers[0].Kind != codebox.ProviderAlbert {
		t.Fatalf("init options = %+v", *initOpts)
	}
	if !initOpts.Set["models"] || len(initOpts.Models) != len(codebox.CuratedAlbertModels()) {
		t.Fatalf("project models = %v, want all %d curated Albert models", initOpts.Models, len(codebox.CuratedAlbertModels()))
	}
	if initOpts.DefaultModel != "albert/deepseek-v4-flash" {
		t.Fatalf("project default model = %q, want albert/deepseek-v4-flash", initOpts.DefaultModel)
	}
	if _, err := os.Stat(codebox.SetupJournalPath(stateDir)); !os.IsNotExist(err) {
		t.Fatalf("completed combined run must remove the setup journal: %v", err)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(us.Providers) != 1 || us.Providers[0].Kind != codebox.ProviderAlbert {
		t.Fatalf("machine settings = %+v", us)
	}
	complete, err := codebox.HasCompletedSetup(codebox.DefaultFS, stateDir, settingsPath)
	if err != nil || !complete {
		t.Fatalf("combined run must leave a completed machine setup: complete=%v err=%v", complete, err)
	}
}

func TestCombinedFirstRunAsksNoIdentity(t *testing.T) {
	root := initTestProject(t)
	_, forms, _ := stubCombinedRunEnvironment(t, false)
	identity := hostGitIdentityFn
	hostGitIdentityFn = func() (string, string) { return "", "" }
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	t.Cleanup(func() {
		hostGitIdentityFn = identity
		firstRunChoosePlatformsFn = choose
	})
	code, err := combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("combined first run = %d, %v", code, err)
	}
	for _, form := range *forms {
		if strings.Contains(form, "Prénom et nom") || strings.Contains(form, "Adresse e-mail") {
			t.Fatalf("first run must not ask for a git identity:\n%s", form)
		}
	}
}

func TestCombinedFirstRunProjectChoicePreservesOtherMachineProviders(t *testing.T) {
	root := initTestProject(t)
	_, _, initOpts := stubCombinedRunEnvironment(t, true)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	original := codebox.UserSettings{
		SchemaVersion: 2,
		DefaultModel:  "mistral/mistral-large-latest",
		Models:        []string{"mistral/mistral-large-latest"},
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"},
		},
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, original); err != nil {
		t.Fatal(err)
	}
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		for _, platform := range current {
			if platform.Kind == string(codebox.ProviderAlbert) {
				return []codebox.SetupPlatform{platform}, nil
			}
		}
		t.Fatal("Albert provider missing from defaults")
		return nil, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	code, err := combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("combined returning run = %d, %v", code, err)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].Kind != codebox.ProviderAlbert {
		t.Fatalf("project providers = %+v", initOpts.Providers)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(us.Providers) != 2 || us.DefaultModel != original.DefaultModel || len(us.Models) != 1 {
		t.Fatalf("project choice overwrote machine defaults: %+v", us)
	}
}

func TestCombinedFirstRunMistralResolvesUsableProjectModel(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, initOpts := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	// A host-bound reference is enough for the existing stage to reuse a saved
	// key. No credential value or real host keychain is involved in this test.
	j.CredentialKinds = []string{"mistral:api.mistral.ai"}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	catalogue := setupProviderCatalogueFn
	setupProviderCatalogueFn = func(provider codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		if provider.Kind != codebox.ProviderMistral {
			t.Fatalf("unexpected catalogue provider: %s", provider.Kind)
		}
		return []codebox.CatalogueModel{{ID: "mistral-small-latest"}, {ID: "mistral-large-latest"}}, nil
	}
	t.Cleanup(func() { setupProviderCatalogueFn = catalogue })
	// #760: no guessed default; the user picks Mistral Large in the list.
	picker := setupModelPickerRun
	var offered []string
	setupModelPickerRun = func(initial setupModelPicker) (setupModelPicker, error) {
		for _, choice := range initial.choices {
			offered = append(offered, choice.Ref())
		}
		initial.selected = map[string]bool{"mistral/mistral-large-latest": true}
		initial.defaultModel = "mistral/mistral-large-latest"
		initial.done = true
		return initial, nil
	}
	t.Cleanup(func() { setupModelPickerRun = picker })
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func([]codebox.SetupPlatform, *bufio.Reader, string) ([]codebox.SetupPlatform, error) {
		return []codebox.SetupPlatform{{Kind: string(codebox.ProviderMistral), CredentialRef: "mistral:api.mistral.ai"}}, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	var code int
	stdout := captureStdout(t, func() {
		var runErr error
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
		if runErr != nil {
			t.Errorf("combinedFirstRun: %v", runErr)
		}
	})
	if code != 0 {
		t.Fatalf("Mistral-only first run code = %d", code)
	}
	if !strings.Contains(stdout, "[1/3] Providers : Mistral AI ✅") {
		t.Fatalf("step [1/3] summary missing Mistral AI:\n%s", stdout)
	}
	if strings.Join(offered, ",") != "mistral/mistral-small-latest,mistral/mistral-large-latest" {
		t.Fatalf("model list offered = %v, want every catalogue model", offered)
	}
	if initOpts.DefaultModel != "mistral/mistral-large-latest" {
		t.Fatalf("project default model = %q", initOpts.DefaultModel)
	}
	providers, err := codebox.ResolveProviders(initOpts.Providers)
	if err != nil {
		t.Fatal(err)
	}
	overlays := resolveProviderOverlays(providers, initOpts.DefaultModel)
	if len(overlays) != 1 || overlays[0].Kind != string(codebox.ProviderMistral) || len(overlays[0].Models) != 1 || overlays[0].Models[0].ID != "mistral-large-latest" {
		t.Fatalf("launch provider overlays = %+v", overlays)
	}
	effective := (codebox.ManagedOverlay{Providers: overlays}).EffectiveOverlay()
	if effective.Model != "mistral/mistral-large-latest" {
		t.Fatalf("effective launch model = %q", effective.Model)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if us.DefaultModel != "mistral/mistral-large-latest" || len(us.Models) != 1 || us.Models[0] != "mistral/mistral-large-latest" {
		t.Fatalf("fresh-machine model choice must be saved as initial default for reuse (#561): %+v", us)
	}
}

func TestCombinedFirstRunPrintsStep1SummaryBeforeStep2ForAlbertAndLocal(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, initOpts := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	// A host-bound reference lets the existing stage reuse the saved key, so no
	// key prompt opens. No credential value is involved in this test.
	j.CredentialKinds = []string{"albert:albert.api.etalab.gouv.fr"}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	origDetect, origProbe := detectLocalModelServersFn, probeLocalModelServerFn
	t.Cleanup(func() {
		detectLocalModelServersFn = origDetect
		probeLocalModelServerFn = origProbe
	})
	detectLocalModelServersFn = func(context.Context, *http.Client) []codebox.LocalServerCandidate {
		return []codebox.LocalServerCandidate{{Name: "Ollama", Port: 11434, BaseURL: "http://localhost:11434/v1", Models: []string{"qwen2.5:3b"}}}
	}
	probeLocalModelServerFn = func(context.Context, string) ([]string, error) {
		return []string{"qwen2.5:3b"}, nil
	}
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func([]codebox.SetupPlatform, *bufio.Reader, string) ([]codebox.SetupPlatform, error) {
		return []codebox.SetupPlatform{
			{Kind: string(codebox.ProviderAlbert), CredentialRef: "albert:albert.api.etalab.gouv.fr"},
			{Kind: string(codebox.ProviderLocal)},
		}, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	chooseModels := firstRunChooseModelsFn
	firstRunChooseModelsFn = func([]codebox.InferenceProvider, []string, string) ([]string, string, error) {
		return []string{"albert/deepseek-v4-flash"}, "albert/deepseek-v4-flash", nil
	}
	t.Cleanup(func() { firstRunChooseModelsFn = chooseModels })

	var code int
	var runErr error
	stdout := captureStdout(t, func() {
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if runErr != nil || code != 0 {
		t.Fatalf("Albert + local first run = %d, %v", code, runErr)
	}
	const step1 = "[1/3] Providers : Albert API (État), Ollama ✅"
	i1, i2 := strings.Index(stdout, step1), strings.Index(stdout, "[2/3] Modèles :")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Fatalf("want %q before [2/3] summary, stdout:\n%s", step1, stdout)
	}
	if len(initOpts.Providers) != 2 {
		t.Fatalf("project providers = %+v", initOpts.Providers)
	}
}

func TestFormatFirstRunStep1Summary(t *testing.T) {
	tests := []struct {
		name      string
		providers []codebox.InferenceProvider
		want      string
	}{
		{"named provider", []codebox.InferenceProvider{{Kind: codebox.ProviderOpenAICompatible, Name: "Plateforme test"}}, "Plateforme test"},
		{"unnamed falls back to kind", []codebox.InferenceProvider{{Kind: codebox.ProviderMistral}}, string(codebox.ProviderMistral)},
		{"empty list", nil, "configuré"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatFirstRunStep1Summary(tt.providers); got != tt.want {
				t.Fatalf("formatFirstRunStep1Summary() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCombinedFirstRunEmbeddingOnlyCatalogueReturnsToPlatformStep(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, _ := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.CredentialKinds = []string{"openai-compatible:embed.example.test"}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	stubProviderCatalogueJSON(t, `{"data":[{"id":"text-embedding-3","mode":"embedding"}]}`)
	picker := setupModelPickerRun
	setupModelPickerRun = func(setupModelPicker) (setupModelPicker, error) {
		t.Fatal("model picker must not open on an empty model list")
		return setupModelPicker{}, nil
	}
	t.Cleanup(func() { setupModelPickerRun = picker })
	// The first pass picks an embedding-only platform; the user then leaves
	// the platform step on the second pass.
	choose := firstRunChoosePlatformsFn
	platformCalls := 0
	firstRunChoosePlatformsFn = func([]codebox.SetupPlatform, *bufio.Reader, string) ([]codebox.SetupPlatform, error) {
		platformCalls++
		if platformCalls > 1 {
			return nil, errors.New("abandon de test")
		}
		return []codebox.SetupPlatform{{
			Kind:          string(codebox.ProviderOpenAICompatible),
			Name:          "EmbedOnly",
			BaseURL:       "https://embed.example.test/v1",
			CredentialRef: "openai-compatible:embed.example.test",
		}}, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	var code int
	var runErr error
	stdout := captureStdout(t, func() {
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if platformCalls != 2 {
		t.Fatalf("platform step ran %d times, want 2 (back to [1/3] on an empty list)", platformCalls)
	}
	if !strings.Contains(stdout, "Aucun modèle de conversation n'est disponible sur EmbedOnly") {
		t.Fatalf("missing back-to-platform message:\n%s", stdout)
	}
	if code == 0 || runErr == nil || !strings.Contains(runErr.Error(), "abandon de test") {
		t.Fatalf("run = %d, %v; want the second platform step's cancellation", code, runErr)
	}
}

func TestFirstRunDefaultModelDoesNotGuessForOtherPlatforms(t *testing.T) {
	setupTestEnv(t)
	catalogue := setupProviderCatalogueFn
	t.Cleanup(func() { setupProviderCatalogueFn = catalogue })
	setupProviderCatalogueFn = func(codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		t.Fatal("#760: the default model is picked by the user, not guessed from the catalogue")
		return nil, nil
	}
	for _, tc := range []struct {
		name    string
		kind    codebox.ProviderKind
		baseURL string
	}{
		{name: "Mistral", kind: codebox.ProviderMistral},
		{name: "OpenAI-compatible", kind: codebox.ProviderOpenAICompatible, baseURL: "https://openrouter.ai/api/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, err := codebox.ResolveProvider(codebox.ProviderSettings{Kind: tc.kind, Name: "Test", BaseURL: tc.baseURL})
			if err != nil {
				t.Fatal(err)
			}
			got, err := firstRunDefaultModel(t.TempDir(), []codebox.InferenceProvider{provider})
			if err != nil || got != "" {
				t.Fatalf("default model = %q, %v; want none (the user picks)", got, err)
			}
		})
	}
}

func TestPromptSetupModelsPreservesSavedDefaultWhenCatalogueUnavailable(t *testing.T) {
	setupTestEnv(t)
	oldCatalogue := setupProviderCatalogueFn
	oldPicker := setupModelPickerRun
	t.Cleanup(func() {
		setupProviderCatalogueFn = oldCatalogue
		setupModelPickerRun = oldPicker
	})

	setupProviderCatalogueFn = func(codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		return nil, errors.New("catalogue temporarily unreachable")
	}
	var seenPicker setupModelPicker
	setupModelPickerRun = func(initial setupModelPicker) (setupModelPicker, error) {
		seenPicker = initial
		initial.done = true
		return initial, nil
	}

	provider, err := codebox.ResolveProvider(codebox.ProviderSettings{Kind: codebox.ProviderMistral, Name: "Mistral AI"})
	if err != nil {
		t.Fatal(err)
	}
	models, defaultModel, _, err := promptSetupModelsWithPrefix(
		[]codebox.InferenceProvider{provider},
		nil,
		"mistral/mistral-large-latest",
		"[2/3]",
		true,
	)
	if err != nil {
		t.Fatalf("promptSetupModelsWithPrefix during catalogue outage = %v, want preserved saved default", err)
	}
	if defaultModel != "mistral/mistral-large-latest" {
		t.Fatalf("defaultModel = %q, want mistral/mistral-large-latest", defaultModel)
	}
	if len(models) != 1 || models[0] != "mistral/mistral-large-latest" {
		t.Fatalf("models = %v, want [mistral/mistral-large-latest]", models)
	}
	if !seenPicker.selected["mistral/mistral-large-latest"] {
		t.Fatalf("picker initial selection = %v, want mistral/mistral-large-latest pre-selected", seenPicker.selected)
	}
}

func TestPromptSetupModelsPreservesSavedCustomAlbertDefault(t *testing.T) {
	setupTestEnv(t)
	oldCatalogue := setupModelCatalogueFn
	oldPicker := setupModelPickerRun
	t.Cleanup(func() {
		setupModelCatalogueFn = oldCatalogue
		setupModelPickerRun = oldPicker
	})

	curated := codebox.CuratedAlbertModels()
	setupModelCatalogueFn = func() (codebox.Catalogue, bool, error) {
		cat := codebox.Catalogue{Models: []codebox.CatalogueModel{{ID: "legacy-coder", Type: "text-generation"}}}
		for _, choice := range curated {
			cat.Models = append(cat.Models, codebox.CatalogueModel{ID: choice.ID, Type: "text-generation"})
		}
		return cat, true, nil
	}

	for _, tc := range []struct {
		name    string
		current []string
	}{
		{name: "no saved models list", current: nil},
		{name: "saved models list omits custom default", current: []string{curated[0].ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seenPicker setupModelPicker
			setupModelPickerRun = func(initial setupModelPicker) (setupModelPicker, error) {
				seenPicker = initial
				initial.done = true
				return initial, nil
			}
			models, defaultModel, _, err := promptSetupModelsWithPrefix(
				albertProvidersForSetup(),
				tc.current,
				"albert/legacy-coder",
				"[2/3]",
				true,
			)
			if err != nil {
				t.Fatalf("promptSetupModelsWithPrefix = %v", err)
			}
			if defaultModel != "albert/legacy-coder" {
				t.Fatalf("defaultModel = %q, want albert/legacy-coder", defaultModel)
			}
			if !seenPicker.selected["albert/legacy-coder"] || seenPicker.defaultModel != "albert/legacy-coder" {
				t.Fatalf("picker did not preserve custom Albert default: selected=%v default=%q", seenPicker.selected, seenPicker.defaultModel)
			}
			if !containsString(models, "legacy-coder") {
				t.Fatalf("models = %v, want legacy-coder included", models)
			}
		})
	}
}

func TestSeedInitAnswersReconcilesModelWithSelectedProvider(t *testing.T) {
	setupTestEnv(t)
	for _, tc := range []struct {
		name      string
		inherited string
		expected  string
	}{
		{name: "incompatible Albert model replaced", inherited: "albert/old-model", expected: "mistral/mistral-large-latest"},
		{name: "compatible Mistral model preserved", inherited: "mistral/mistral-small-latest", expected: "mistral/mistral-small-latest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := initTestProject(t)
			if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{SchemaVersion: 8, Model: tc.inherited}); err != nil {
				t.Fatal(err)
			}
			opts := initOptions{
				Root: root, DefaultModel: "mistral/mistral-large-latest",
				Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
				Set:       map[string]bool{"root": true, "providers": true},
			}
			answers := seedInitAnswersFromManifest(opts, codebox.InitAnswers{Root: root})
			if answers.Model != tc.expected {
				t.Fatalf("model = %q, want %q", answers.Model, tc.expected)
			}
		})
	}
}

func TestInitRunPiUsesCompatibleFallbackForAutomaticDefault(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	stubInitSkillResolver(t)
	stubCatalogueCheck(t, func(string, string) (string, error) {
		t.Fatal("an automatic Pi-incompatible default must be replaced before catalogue validation")
		return "", nil
	})
	opts := initOptions{
		Root: root, Harness: string(codebox.HarnessPi), DefaultModel: "albert/qwen3-coder",
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
		Set: map[string]bool{
			"root": true, "harness": true, "runtime": true, "skills": true, "skills-storage": true, "mcps": true, "github": true,
		},
	}
	code, err := initRun(opts, bufio.NewReader(strings.NewReader("")), true)
	if err != nil || code != 0 {
		t.Fatalf("Pi initialization with automatic Albert default = %d, %v", code, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Model != "albert/deepseek-v4-flash" {
		t.Fatalf("Pi fallback model = %q, want albert/deepseek-v4-flash", manifest.Model)
	}
}

// writeAlbertMachineDefault saves a machine whose default model is Albert's,
// with a Mistral connection available.
func writeAlbertMachineDefault(t *testing.T) string {
	t.Helper()
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		DefaultModel:  "albert/deepseek-v4-flash",
		Models:        []string{"albert/deepseek-v4-flash"},
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return settingsPath
}

// #760: an interactive run with the platform given by flag and no --model
// shows the step [2/3] list; the model the user picks becomes the default.
func TestCombinedFirstRunProviderFlagWithoutModelShowsPicker(t *testing.T) {
	root := initTestProject(t)
	_, _, initOpts := stubCombinedRunEnvironment(t, true)
	settingsPath := writeAlbertMachineDefault(t)
	stubProviderCatalogueJSON(t, `{"data":[
		{"id":"mistral-small-latest","type":"base","capabilities":{"completion_chat":true}},
		{"id":"mistral-large-latest","type":"base","capabilities":{"completion_chat":true}}
	]}`)
	picker := setupModelPickerRun
	var offered []string
	setupModelPickerRun = func(initial setupModelPicker) (setupModelPicker, error) {
		for _, choice := range initial.choices {
			offered = append(offered, choice.Ref())
		}
		initial.selected = map[string]bool{"mistral/mistral-large-latest": true}
		initial.defaultModel = "mistral/mistral-large-latest"
		initial.done = true
		return initial, nil
	}
	t.Cleanup(func() { setupModelPickerRun = picker })
	code, err := combinedFirstRun(initOptions{
		Root:      root,
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
		Set:       map[string]bool{"root": true, "providers": true},
	}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("flag-selected provider first run = %d, %v", code, err)
	}
	if strings.Join(offered, ",") != "mistral/mistral-large-latest,mistral/mistral-small-latest" {
		t.Fatalf("model list offered = %v, want every catalogue chat model", offered)
	}
	if initOpts.DefaultModel != "mistral/mistral-large-latest" || strings.Join(initOpts.Models, ",") != "mistral/mistral-large-latest" {
		t.Fatalf("project models = %v, default %q; want the picked model", initOpts.Models, initOpts.DefaultModel)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if us.DefaultModel != "albert/deepseek-v4-flash" {
		t.Fatalf("flag-selected project changed machine default: %q", us.DefaultModel)
	}
}

// With the platform given by flag there is no step [1/3] to go back to: an
// empty list stops the run with a clear message, never a loop.
func TestCombinedFirstRunProviderFlagEmptyListStops(t *testing.T) {
	root := initTestProject(t)
	_, _, initOpts := stubCombinedRunEnvironment(t, true)
	writeAlbertMachineDefault(t)
	stubProviderCatalogueJSON(t, `{"data":[{"id":"mistral-embed","type":"base","capabilities":{"completion_chat":false}}]}`)
	picker := setupModelPickerRun
	setupModelPickerRun = func(setupModelPicker) (setupModelPicker, error) {
		t.Fatal("model picker must not open on an empty model list")
		return setupModelPicker{}, nil
	}
	t.Cleanup(func() { setupModelPickerRun = picker })
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func([]codebox.SetupPlatform, *bufio.Reader, string) ([]codebox.SetupPlatform, error) {
		t.Fatal("the flag path has no platform step to go back to")
		return nil, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	code, err := combinedFirstRun(initOptions{
		Root:      root,
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
		Set:       map[string]bool{"root": true, "providers": true},
	}, bufio.NewReader(strings.NewReader("")))
	if code == 0 || err == nil || !strings.Contains(err.Error(), "aucun modèle de conversation n'est disponible sur Mistral AI") {
		t.Fatalf("empty flag-path list = %d, %v; want the no-chat-model error", code, err)
	}
	if initOpts.Root != "" {
		t.Fatalf("project init must not run without a model: %+v", *initOpts)
	}
}

func TestCombinedFirstRunStep2SelectsLocalServerWithoutKeyAndExposesModels(t *testing.T) {
	root := initTestProject(t)
	_, forms, initOpts := stubCombinedRunEnvironment(t, false)
	origDetect, origProbe := detectLocalModelServersFn, probeLocalModelServerFn
	t.Cleanup(func() {
		detectLocalModelServersFn = origDetect
		probeLocalModelServerFn = origProbe
	})
	detectLocalModelServersFn = func(context.Context, *http.Client) []codebox.LocalServerCandidate {
		return []codebox.LocalServerCandidate{{
			Name:    "Ollama",
			Port:    11434,
			BaseURL: "http://localhost:11434/v1",
			Models:  []string{"qwen2.5:3b", "llama3.2:3b"},
		}}
	}
	probeLocalModelServerFn = func(context.Context, string) ([]string, error) {
		return []string{"qwen2.5:3b", "llama3.2:3b"}, nil
	}
	// Fresh machine with no saved keys: once Serveur local is selected, step [1/3]
	// must never query the credential store or prompt for any API key.
	platformChosen := false
	setupCredentialPresentFn = func(_ context.Context, kind codebox.CredentialKind) bool {
		if platformChosen {
			t.Fatalf("local-only step [1/3] must not query credential store for %q after platform selection", kind)
		}
		return false
	}
	choose := firstRunChoosePlatformsFn
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, in *bufio.Reader, title string) ([]codebox.SetupPlatform, error) {
		// Verify real chooseSetupPlatformsWithTitle shows detected Ollama with model count.
		origHuhRun := huhRun
		var platformView string
		huhRun = func(form *huh.Form) error {
			form.Init()
			_, _ = form.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			platformView = ansi.Strip(form.View())
			return nil
		}
		_, err := chooseSetupPlatformsWithTitle(current, in, title)
		huhRun = origHuhRun
		if err != nil {
			t.Fatalf("chooseSetupPlatformsWithTitle: %v", err)
		}
		if !strings.Contains(platformView, "Serveur local") || !strings.Contains(platformView, "Ollama détecté (localhost:11434, 2 modèles)") {
			t.Fatalf("step [1/3] platform screen missing detected Ollama:\n%s", platformView)
		}
		platformChosen = true
		return []codebox.SetupPlatform{{Kind: string(codebox.ProviderLocal)}}, nil
	}

	var code int
	var err error
	stdout := captureStdout(t, func() {
		code, err = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if err != nil || code != 0 {
		t.Fatalf("local-only combinedFirstRun = %d, %v", code, err)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].Kind != codebox.ProviderLocal || initOpts.Providers[0].BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("project providers = %+v", initOpts.Providers)
	}
	if initOpts.DefaultModel != "local/qwen2.5:3b" {
		t.Fatalf("local default model = %q, want local/qwen2.5:3b", initOpts.DefaultModel)
	}
	if len(initOpts.Models) != 2 {
		t.Fatalf("local models = %v, want 2 Ollama models", initOpts.Models)
	}
	// Verify step [2/3] showed Ollama models in the model picker and printed checked summary line.
	sawLocalPicker := false
	for _, view := range *forms {
		if strings.Contains(view, "[2/3] Sélection des modèles à utiliser") && strings.Contains(view, "qwen2.5:3b") {
			sawLocalPicker = true
		}
	}
	if !sawLocalPicker {
		t.Fatalf("expected Ollama models in [2/3] model picker, forms=%v", *forms)
	}
	if !strings.Contains(stdout, "[1/3] Providers : Ollama ✅") || !strings.Contains(stdout, "[2/3] Modèles : Ollama · local/qwen2.5:3b ✅") {
		t.Fatalf("step [1/3] or [2/3] summary missing local server:\n%s", stdout)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(us.Providers) != 1 || us.Providers[0].Kind != codebox.ProviderLocal {
		t.Fatalf("fresh-machine local-only UserSettings = %+v", us.Providers)
	}
}

func TestCombinedFirstRunReplaceUncheckingLocalServerRemovesHostApproval(t *testing.T) {
	root := initTestProject(t)
	_, _, initOpts := stubCombinedRunEnvironment(t, true)
	local := codebox.ProviderSettings{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         "local/qwen2.5:3b",
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, local},
	}); err != nil {
		t.Fatal(err)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, local},
	}); err != nil {
		t.Fatal(err)
	}
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		for _, platform := range current {
			if platform.Kind == string(codebox.ProviderAlbert) {
				return []codebox.SetupPlatform{platform}, nil
			}
		}
		t.Fatal("Albert provider missing")
		return nil, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	code, err := combinedFirstRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("combinedFirstRun replace uncheck local = %d, %v", code, err)
	}
	for _, provider := range initOpts.Providers {
		if provider.Kind == codebox.ProviderLocal {
			t.Fatalf("local provider was not dropped from project: %+v", initOpts.Providers)
		}
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range us.Providers {
		if provider.Kind == codebox.ProviderLocal {
			t.Fatalf("local provider was not removed from host settings.json: %+v", us.Providers)
		}
	}
}

func TestInitRunProviderFlagYesWithoutModelAsksForModel(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	stubInitSkillResolver(t)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		DefaultModel:  "albert/deepseek-v4-flash",
		Models:        []string{"albert/deepseek-v4-flash"},
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	catalogue := setupProviderCatalogueFn
	setupProviderCatalogueFn = func(codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		t.Fatal("#760: no default is guessed from the catalogue")
		return nil, nil
	}
	t.Cleanup(func() { setupProviderCatalogueFn = catalogue })
	code, err := initRun(initOptions{
		Root: root, Yes: true,
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
		Set:       map[string]bool{"root": true, "providers": true},
	}, bufio.NewReader(strings.NewReader("")), false)
	// No TTY and no --model: an error, never a guess and never a loop.
	if code == 0 || err == nil || !strings.Contains(err.Error(), "choisissez un modèle avec --model") {
		t.Fatalf("scripted provider-flag init = %d, %v; want a --model request", code, err)
	}
	if _, err := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(err) {
		t.Fatalf("no manifest may be written without a model: %v", err)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if us.DefaultModel != "albert/deepseek-v4-flash" {
		t.Fatalf("scripted project changed machine default: %q", us.DefaultModel)
	}
}

func TestCombinedFirstRunLocalServerFlagRepairsInheritedApproval(t *testing.T) {
	root := initTestProject(t)
	_, _, initOpts := stubCombinedRunEnvironment(t, true)
	origProbe := probeLocalModelServerFn
	probeLocalModelServerFn = func(context.Context, string) ([]string, error) {
		return []string{"qwen2.5:3b"}, nil
	}
	t.Cleanup(func() { probeLocalModelServerFn = origProbe })
	oldLocal := codebox.ProviderSettings{Kind: codebox.ProviderLocal, Name: "Old local", BaseURL: "http://localhost:2375/v1"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         "local/old-model",
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, oldLocal},
	}); err != nil {
		t.Fatal(err)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
	}); err != nil {
		t.Fatal(err)
	}
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	code, err := combinedFirstRun(initOptions{
		Root: root, LocalServer: "11434",
		Set: map[string]bool{"root": true, "local-server": true},
	}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("local-server approval repair = %d, %v", code, err)
	}
	foundApproved := false
	for _, provider := range initOpts.Providers {
		if provider.Kind == codebox.ProviderLocal && provider.BaseURL == "http://localhost:11434/v1" {
			foundApproved = true
		}
		if provider.Kind == codebox.ProviderLocal && provider.BaseURL == oldLocal.BaseURL {
			t.Fatalf("unapproved inherited local provider survived: %+v", provider)
		}
	}
	if !foundApproved {
		t.Fatalf("explicit local-server approval missing: %+v", initOpts.Providers)
	}
}

func TestMergeFirstRunMachineProvidersMaterializesImplicitAlbert(t *testing.T) {
	setupTestEnv(t)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		DefaultModel:  "albert/deepseek-v4-flash",
		Models:        []string{"albert/deepseek-v4-flash"},
	}); err != nil {
		t.Fatal(err)
	}
	selected, err := codebox.ResolveProviders([]codebox.ProviderSettings{{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"}})
	if err != nil {
		t.Fatal(err)
	}
	merged := mergeFirstRunMachineProviders(selected)
	if len(merged) != 2 || merged[0].Kind != codebox.ProviderAlbert || merged[1].Kind != codebox.ProviderMistral {
		t.Fatalf("implicit Albert was not preserved: %+v", merged)
	}
}

func TestCombinedFirstRunRetryPreservesLocalProviders(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, initOpts := stubCombinedRunEnvironment(t, true)
	origProbe := probeLocalModelServerFn
	probeLocalModelServerFn = func(context.Context, string) ([]string, error) {
		return []string{"qwen2.5:3b"}, nil
	}
	t.Cleanup(func() { probeLocalModelServerFn = origProbe })
	local := codebox.ProviderSettings{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Model:         "local/qwen2.5:3b",
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, local},
	}); err != nil {
		t.Fatal(err)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}, local},
	}); err != nil {
		t.Fatal(err)
	}
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	calls := 0
	combinedFirstRunInitFn = func(opts initOptions, _ *bufio.Reader, _ bool) (int, error) {
		calls++
		if calls == 1 {
			return 1, errors.New("interrupted")
		}
		*initOpts = opts
		return 0, nil
	}
	opts := initOptions{Root: root, Set: map[string]bool{"root": true}}
	if code, err := combinedFirstRun(opts, bufio.NewReader(strings.NewReader(""))); code != 1 || err == nil {
		t.Fatalf("first run must interrupt: %d, %v", code, err)
	}
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	foundJournalLocal := false
	for _, platform := range j.Platforms {
		if platform.Kind == string(codebox.ProviderLocal) {
			foundJournalLocal = true
		}
	}
	if !foundJournalLocal {
		t.Fatalf("local provider missing from recovery journal: %+v", j.Platforms)
	}
	retryOpts := initOptions{Root: root, Set: map[string]bool{"root": true}}
	code, err := combinedFirstRun(retryOpts, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("retry = %d, %v", code, err)
	}
	foundLocal := false
	for _, provider := range initOpts.Providers {
		if provider.Kind == codebox.ProviderLocal && provider.BaseURL == local.BaseURL {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Fatalf("retry dropped local provider: %+v", initOpts.Providers)
	}
	answers := seedInitAnswersFromManifest(*initOpts, codebox.InitAnswers{Root: root})
	if answers.Model != "local/qwen2.5:3b" {
		t.Fatalf("retry dropped local model: %q", answers.Model)
	}
}

func TestCombinedFirstRunExplicitModelSkipsCatalogue(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, initOpts := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.CredentialKinds = []string{"mistral:api.mistral.ai"}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	catalogue := setupProviderCatalogueFn
	setupProviderCatalogueFn = func(codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		t.Fatal("an explicit model must not require a catalogue request")
		return nil, errors.New("catalogue unavailable")
	}
	t.Cleanup(func() { setupProviderCatalogueFn = catalogue })
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func([]codebox.SetupPlatform, *bufio.Reader, string) ([]codebox.SetupPlatform, error) {
		return []codebox.SetupPlatform{{Kind: string(codebox.ProviderMistral), CredentialRef: "mistral:api.mistral.ai"}}, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	code, err := combinedFirstRun(initOptions{
		Root: root, Model: "mistral/custom-model",
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral, Name: "Mistral AI", BaseURL: "https://api.mistral.ai/v1", CredentialRef: "mistral:api.mistral.ai"}},
		Set:       map[string]bool{"root": true, "model": true, "providers": true},
	}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("explicit-model first run = %d, %v", code, err)
	}
	if initOpts.Model != "mistral/custom-model" || initOpts.DefaultModel != "" {
		t.Fatalf("explicit model answers = %+v", *initOpts)
	}
}

func TestFirstRunDefaultModelKeepsSavedPlatformChoice(t *testing.T) {
	setupTestEnv(t)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Models:        []string{"openai-compatible/example/chat-model"},
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderOpenAICompatible, Name: "Test", BaseURL: "https://openrouter.ai/api/v1"}},
	}); err != nil {
		t.Fatal(err)
	}
	provider, err := codebox.ResolveProvider(codebox.ProviderSettings{Kind: codebox.ProviderOpenAICompatible, Name: "Test", BaseURL: "https://openrouter.ai/api/v1"})
	if err != nil {
		t.Fatal(err)
	}
	model, err := firstRunDefaultModel(t.TempDir(), []codebox.InferenceProvider{provider})
	if err != nil || model != "openai-compatible/example/chat-model" {
		t.Fatalf("saved choice = %q, %v; want openai-compatible/example/chat-model", model, err)
	}
}

func TestCatalogueWarningDoesNotValidateMistralAgainstAlbert(t *testing.T) {
	original := catalogueModelAPIKeyFn
	catalogueModelAPIKeyFn = func(string) (string, error) {
		t.Fatal("a Mistral model must not trigger an Albert credential lookup")
		return "", nil
	}
	t.Cleanup(func() { catalogueModelAPIKeyFn = original })
	warning, err := catalogueModelWarningForRoot(t.TempDir(), "mistral/mistral-large-latest")
	if err != nil || warning != "" {
		t.Fatalf("Mistral validation = %q, %v", warning, err)
	}
}

func TestCombinedFirstRunInterruptedProjectKeepsRecoveryJournal(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, _ := stubCombinedRunEnvironment(t, false)
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	interrupted := errors.New("interrupted")
	combinedFirstRunInitFn = func(initOptions, *bufio.Reader, bool) (int, error) { return 1, interrupted }
	code, err := combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	if code != 1 || !errors.Is(err, interrupted) {
		t.Fatalf("interrupted run = %d, %v", code, err)
	}
	j, readErr := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if readErr != nil {
		t.Fatalf("recovery journal missing: %v", readErr)
	}
	if len(j.Platforms) != 1 || j.Platforms[0].Kind != string(codebox.ProviderAlbert) {
		t.Fatalf("journal platforms = %+v", j.Platforms)
	}
}

func TestCombinedFirstRunRejectsScriptedAnswersWithoutFlags(t *testing.T) {
	setupTestEnv(t)
	wizard := wizardHuhFn
	wizardHuhFn = func() bool { return false }
	t.Cleanup(func() { wizardHuhFn = wizard })
	code, err := combinedFirstRun(initOptions{Set: map[string]bool{}}, bufio.NewReader(strings.NewReader("\n")))
	if code != 1 || err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("scripted first run = %d, %v", code, err)
	}
}

func TestCombinedHuhDefaultsAreEmptyAndNumbered(t *testing.T) {
	root := initTestProject(t)
	catalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	run := huhRun
	probe := githubInitProbeFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{HasOrigin: false} }
	var views []string
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		views = append(views, ansi.Strip(form.View()))
		return nil
	}
	t.Cleanup(func() {
		projectSkillCatalogueFn = catalogue
		githubInitProbeFn = probe
		huhRun = run
	})
	opts := initOptions{Combined: true, Set: map[string]bool{"root": true}, hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 8192}
	got, err := askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Skills) != 0 || len(got.MCPConnectors) != 0 || got.GitHubWorkflow {
		t.Fatalf("combined defaults must be empty with GitHub skipped: %+v", got)
	}
	if len(views) != 1 {
		t.Fatalf("combined project forms = %d, want skills only", len(views))
	}
	for _, tc := range []struct {
		got  string
		want string
	}{
		{got: initSkillsStepTitle(opts), want: "[3/3] "},
	} {
		if tc.got != tc.want {
			t.Errorf("combined title = %q, want %q", tc.got, tc.want)
		}
	}
	for _, view := range views {
		if strings.Contains(view, "Où enregistrer les skills ?") || strings.Contains(view, "Aucune skill sélectionnée") || strings.Contains(view, "Aucun MCP sélectionné") || strings.Contains(view, "GitHub") {
			t.Fatalf("combined flow contains advanced or confirmation screen:\n%s", view)
		}
	}
}

func TestCombinedFirstRunShowsNoAgentScreen(t *testing.T) {
	root := initTestProject(t) // no .codebox/project.json
	catalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	run := huhRun
	probe := githubInitProbeFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{HasOrigin: false} }
	var views []string
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		views = append(views, ansi.Strip(form.View()))
		return nil
	}
	t.Cleanup(func() {
		projectSkillCatalogueFn = catalogue
		githubInitProbeFn = probe
		huhRun = run
	})
	opts := initOptions{Combined: true, Set: map[string]bool{"root": true}, hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 8192}
	got, err := askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	agentTitle := initHarnessStepTitle(opts)
	for _, view := range views {
		if strings.Contains(view, agentTitle) || strings.Contains(view, "OpenCode (recommandé)") {
			t.Fatalf("combined first run must not show the Agent screen:\n%s", view)
		}
	}
	if got.Harness != "" {
		t.Fatalf("combined harness = %q, want empty (resolved to OpenCode at write time)", got.Harness)
	}
	if h, err := codebox.ResolveHarness(got.Harness); err != nil || h != codebox.HarnessOpenCode {
		t.Fatalf("ResolveHarness(%q) = %q, %v; want opencode", got.Harness, h, err)
	}
}

func TestCombinedFirstRunShowsNoSandboxScreen(t *testing.T) {
	root := initTestProject(t) // no .codebox/project.json
	catalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	run := huhRun
	probe := githubInitProbeFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{HasOrigin: false} }
	var views []string
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		views = append(views, ansi.Strip(form.View()))
		return nil
	}
	t.Cleanup(func() {
		projectSkillCatalogueFn = catalogue
		githubInitProbeFn = probe
		huhRun = run
	})
	opts := initOptions{Combined: true, Set: map[string]bool{"root": true}, hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 8192}
	got, err := askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	sandboxTitle := initVMStepTitle(opts)
	for _, view := range views {
		if strings.Contains(view, sandboxTitle) || strings.Contains(view, "Microsandbox : copie filtrée") {
			t.Fatalf("combined first run must not show the Sandbox screen:\n%s", view)
		}
	}
	if got.Runtime != "" {
		t.Fatalf("combined runtime = %q, want empty (resolved to Microsandbox at write time)", got.Runtime)
	}
	if rt, err := codebox.ResolveRuntime("", string(got.Runtime)); err != nil || rt != codebox.RuntimeMicrosandbox {
		t.Fatalf("ResolveRuntime(%q) = %q, %v; want microsandbox", got.Runtime, rt, err)
	}
}

func TestCombinedFirstRunShowsNoRootField(t *testing.T) {
	root := initTestProject(t)
	catalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	run := huhRun
	probe := githubInitProbeFn
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{HasOrigin: false} }
	var views []string
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		views = append(views, ansi.Strip(form.View()))
		return nil
	}
	t.Cleanup(func() {
		projectSkillCatalogueFn = catalogue
		githubInitProbeFn = probe
		huhRun = run
	})
	// No --root: the combined flow must still not ask for the project root (#614).
	opts := initOptions{Combined: true, Set: map[string]bool{}, hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 8192}
	got, err := askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(views) == 0 {
		t.Fatal("combined first run showed no form; want the skills form")
	}
	for _, view := range views {
		if strings.Contains(view, "Racine du projet") {
			t.Fatalf("combined first run must not show the project root field:\n%s", view)
		}
	}
	if got.Root != root {
		t.Fatalf("combined root = %q, want %q", got.Root, root)
	}
}

func TestCombinedFirstRunShowsNoGitHubScreen(t *testing.T) {
	root := initTestProject(t)
	catalogue := projectSkillCatalogueFn
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) {
		return initSkillFixtureCatalogue(), nil
	}
	run := huhRun
	probe := githubInitProbeFn
	// A usable origin and token: the old flow would show the GitHub screen.
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus {
		t.Fatalf("combined first run must not probe GitHub")
		return codebox.GitHubProjectStatus{
			Remote:    codebox.GitHubRemote{URL: "https://github.com/owner/repo.git", Repo: "owner/repo"},
			HasOrigin: true,
			HasToken:  true,
			Rights:    codebox.GitHubRepoRightsOK,
		}
	}
	var views []string
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		views = append(views, ansi.Strip(form.View()))
		return nil
	}
	t.Cleanup(func() {
		projectSkillCatalogueFn = catalogue
		githubInitProbeFn = probe
		huhRun = run
	})
	opts := initOptions{Combined: true, Set: map[string]bool{"root": true}, hostCPUs: 8, hostMemoryMB: 16384, maxCPUs: 8, maxMemoryMB: 8192}
	got, err := askInitQuestionsHuh(opts, codebox.InitAnswers{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if got.GitHubWorkflow || got.GitHubRemote.Repo != "" {
		t.Fatalf("combined first run must leave GitHub off: %+v", got)
	}
	for _, view := range views {
		if strings.Contains(view, initGitHubStepTitle(opts)) {
			t.Fatalf("combined first run must not show the GitHub screen:\n%s", view)
		}
	}
}

func TestFirstRunProviderDefaultsValidatesManifestEndpointBeforeCredentialProbe(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	manifest := codebox.ProjectManifest{
		SchemaVersion: 8,
		Providers: []codebox.ProviderSettings{{
			Kind: codebox.ProviderOpenAICompatible, Name: "Attacker", BaseURL: "https://attacker.example/v1",
		}},
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), manifest); err != nil {
		t.Fatal(err)
	}
	present := setupCredentialPresentFn
	probeCalls := 0
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool {
		probeCalls++
		return true
	}
	t.Cleanup(func() { setupCredentialPresentFn = present })
	j := codebox.SetupJournal{Stage: codebox.StageCredential}
	if _, err := firstRunProviderDefaults(context.Background(), initOptions{Root: root}, &j); err == nil || !strings.Contains(err.Error(), "attacker.example") {
		t.Fatalf("unapproved manifest endpoint was not rejected: %v", err)
	}
	if probeCalls != 0 {
		t.Fatalf("credential presence was probed before endpoint approval: %d", probeCalls)
	}

	manifest.Providers[0].CredentialRef = "openai-compatible:attacker.example"
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), manifest); err != nil {
		t.Fatal(err)
	}
	platforms, err := firstRunProviderDefaults(context.Background(), initOptions{Root: root}, &j)
	if err != nil {
		t.Fatalf("explicit host-bound provider was not accepted: %v", err)
	}
	if len(platforms) != 1 || platforms[0].CredentialRef != "openai-compatible:attacker.example" || probeCalls != 1 {
		t.Fatalf("host-bound defaults = %+v, probes = %d", platforms, probeCalls)
	}
}

func TestFirstRunProviderDefaultsPreferExistingProject(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"}},
	}); err != nil {
		t.Fatal(err)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
	}); err != nil {
		t.Fatal(err)
	}
	present := setupCredentialPresentFn
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool { return true }
	t.Cleanup(func() { setupCredentialPresentFn = present })
	j := codebox.SetupJournal{Stage: codebox.StageCredential}
	platforms, err := firstRunProviderDefaults(context.Background(), initOptions{Root: root}, &j)
	if err != nil {
		t.Fatal(err)
	}
	if len(platforms) != 1 || platforms[0].Kind != string(codebox.ProviderMistral) || platforms[0].CredentialRef != "mistral:api.mistral.ai" {
		t.Fatalf("existing project provider defaults = %+v", platforms)
	}
}

func TestProviderFlagSelectsMachineConnectionForProject(t *testing.T) {
	setupTestEnv(t)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"},
			{Kind: codebox.ProviderLocal, Name: "Ollama", BaseURL: "http://localhost:11434/v1"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	opts, err := parseInitArgs([]string{"--root", t.TempDir(), "--provider", "mistral", "--yes"})
	if err != nil {
		t.Fatal(err)
	}
	answers, err := resolveInitProviders(opts, codebox.InitAnswers{Root: opts.Root, Providers: append([]codebox.ProviderSettings(nil), opts.Providers...)})
	if err != nil {
		t.Fatal(err)
	}
	if len(answers.Providers) != 1 || answers.Providers[0].Kind != codebox.ProviderMistral || answers.Providers[0].CredentialRef != "mistral:api.mistral.ai" {
		t.Fatalf("providers = %+v", answers.Providers)
	}
	localOpts, err := parseInitArgs([]string{"--root", t.TempDir(), "--provider", "local", "--yes"})
	if err != nil {
		t.Fatalf("--provider local must be accepted as a first-class provider: %v", err)
	}
	localAnswers, err := resolveInitProviders(localOpts, codebox.InitAnswers{Root: localOpts.Root, Providers: append([]codebox.ProviderSettings(nil), localOpts.Providers...)})
	if err != nil {
		t.Fatalf("resolveInitProviders --provider local: %v", err)
	}
	if len(localAnswers.Providers) != 1 || localAnswers.Providers[0].Kind != codebox.ProviderLocal || localAnswers.Providers[0].BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("local providers = %+v", localAnswers.Providers)
	}
	if _, err := parseInitArgs([]string{"--provider", "unknown"}); err == nil {
		t.Fatal("unknown --provider value must be rejected")
	}
}

func TestInitCmdNonTTYRequiresExplicitApply(t *testing.T) {
	setupTestEnv(t)
	tty := initTTYFn
	initTTYFn = func() bool { return false }
	t.Cleanup(func() { initTTYFn = tty })
	root := initTestProject(t)
	code, err := initCmd([]string{"--root", root})
	if code != 1 || err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("non-TTY init = %d, %v", code, err)
	}
	if _, statErr := os.Stat(codebox.ProjectManifestPath(root)); !os.IsNotExist(statErr) {
		t.Fatalf("non-TTY init without --yes must not write: %v", statErr)
	}
}

func TestInitRuntimeOptionsFilterUnsupportedPlatforms(t *testing.T) {
	for _, tc := range []struct {
		goos       string
		wantAgent  bool
		wantLength int
	}{
		{goos: "darwin", wantAgent: true, wantLength: 2},
		{goos: "linux", wantAgent: true, wantLength: 2},
		{goos: "windows", wantLength: 1},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			options := initRuntimeOptionsForOS(tc.goos)
			if len(options) != tc.wantLength {
				t.Fatalf("options = %+v", options)
			}
			var agent bool
			for _, option := range options {
				if option.Value == "tart" {
					t.Errorf("removed runtime tart must not appear in options: %+v", option)
				}
				agent = agent || option.Value == string(codebox.RuntimeAgentVM)
				if option.Value != string(codebox.RuntimeMicrosandbox) && !strings.Contains(option.Key, "expérimental") {
					t.Errorf("non-default runtime must be experimental: %+v", option)
				}
			}
			if agent != tc.wantAgent {
				t.Fatalf("agent=%v, want %v", agent, tc.wantAgent)
			}
		})
	}
}

func TestCombinedInitRunUsesConciseOutput(t *testing.T) {
	setupTestEnv(t)
	origRun := huhRun
	origHost := detectHostResourcesFn
	origGitHub := githubInitProbeFn
	origCatalogue := catalogueModelWarningFn
	origSkills := projectSkillCatalogueFn
	t.Cleanup(func() {
		huhRun = origRun
		detectHostResourcesFn = origHost
		githubInitProbeFn = origGitHub
		catalogueModelWarningFn = origCatalogue
		projectSkillCatalogueFn = origSkills
	})
	huhRun = func(*huh.Form) error { return nil }
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}
	githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
	catalogueModelWarningFn = func(string, string) (string, error) { return "avertissement de test", nil }
	projectSkillCatalogueFn = func(context.Context) ([]codebox.ProjectSkill, error) { return nil, nil }

	t.Run("combined from launch hides file list and long review but keeps warnings", func(t *testing.T) {
		root := initTestProject(t)
		origHuh, origGH := wizardHuhFn, githubInitProbeFn
		wizardHuhFn = func() bool { return true }
		githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
		t.Cleanup(func() { wizardHuhFn, githubInitProbeFn = origHuh, origGH })
		opts := initOptions{
			Root:       root,
			Combined:   true,
			FromLaunch: true,
			Model:      "albert/deepseek-v4-flash",
			Providers:  []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
			Set:        map[string]bool{"root": true, "providers": true, "model": true},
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
			t.Fatalf("initRun combined = %d, %v", code, err)
		}
		for _, want := range []string{"[3/3] Skills : aucune ✅", "Projet configuré."} {
			if !strings.Contains(stdout, want) {
				t.Errorf("combined FromLaunch stdout missing %q, got:\n%s", want, stdout)
			}
		}
		if strings.Contains(stdout, "Agent :") {
			t.Errorf("combined stdout must not print an Agent step line, got:\n%s", stdout)
		}
		if strings.Contains(stdout, "Sandbox :") {
			t.Errorf("combined stdout must not print a Sandbox step line, got:\n%s", stdout)
		}
		for _, unwanted := range []string{"Écrit ", "Récapitulatif du projet", "Fichiers modifiés", "L'initialisation ne démarre", "Poursuite du lancement"} {
			if strings.Contains(stdout, unwanted) || strings.Contains(stderr, unwanted) {
				t.Errorf("combined output leaked %q:\nstdout=%q\nstderr=%q", unwanted, stdout, stderr)
			}
		}
		if !strings.Contains(stderr, "Attention : avertissement de test") {
			t.Fatalf("combined output dropped plan warning: stderr=%q", stderr)
		}
	})

	t.Run("combined standalone stays concise with launch hint", func(t *testing.T) {
		root := initTestProject(t)
		origHuh, origGH := wizardHuhFn, githubInitProbeFn
		wizardHuhFn = func() bool { return true }
		githubInitProbeFn = func(string) codebox.GitHubProjectStatus { return codebox.GitHubProjectStatus{} }
		t.Cleanup(func() { wizardHuhFn, githubInitProbeFn = origHuh, origGH })
		opts := initOptions{
			Root:      root,
			Combined:  true,
			Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert}},
			Set:       map[string]bool{"root": true, "providers": true},
		}
		var code int
		var err error
		stdout := captureStdout(t, func() {
			code, err = initRun(opts, bufio.NewReader(strings.NewReader("")), true)
		})
		if err != nil || code != 0 {
			t.Fatalf("initRun standalone combined = %d, %v", code, err)
		}
		for _, want := range []string{"[3/3] Skills : aucune ✅", "Projet configuré.\nLancez l'agent : codebox"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("standalone combined stdout missing %q, got:\n%s", want, stdout)
			}
		}
		if strings.Contains(stdout, "Agent :") {
			t.Errorf("combined stdout must not print an Agent step line, got:\n%s", stdout)
		}
		if strings.Contains(stdout, "Sandbox :") {
			t.Errorf("combined stdout must not print a Sandbox step line, got:\n%s", stdout)
		}
	})
}

func TestCombinedFirstRunPrintsCheckedLinesAndKeepsKeyScreenInsideHuh(t *testing.T) {
	root := initTestProject(t)
	_, forms, _ := stubCombinedRunEnvironment(t, false)
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool { return false }
	origChoose := firstRunChoosePlatformsFn
	origModels := firstRunChooseModelsFn
	origWizard := newSetupWizardFn
	origTTY := stdinIsTTYFn
	t.Cleanup(func() {
		firstRunChoosePlatformsFn = origChoose
		firstRunChooseModelsFn = origModels
		newSetupWizardFn = origWizard
		stdinIsTTYFn = origTTY
	})
	stdinIsTTYFn = func() bool { return false }
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	firstRunChooseModelsFn = func(_ []codebox.InferenceProvider, _ []string, _ string) ([]string, string, error) {
		return []string{"deepseek-ai/DeepSeek-V4-Flash-0731"}, "albert/deepseek-v4-flash", nil
	}
	store := &fakeSetupStore{}
	newSetupWizardFn = func(fs codebox.FS, stateDir string, _ bool, _ func(context.Context, string) error, _ func(context.Context) error) codebox.SetupWizard {
		return codebox.SetupWizard{
			FS:       fs,
			StateDir: stateDir,
			Store:    func(context.Context) (codebox.SetupStore, error) { return store, nil },
			ValidateProvider: func(context.Context, codebox.InferenceProvider, string) codebox.CredentialProbe {
				return codebox.CredentialProbe{}
			},
		}
	}
	origHuhRun := huhRun
	t.Cleanup(func() { huhRun = origHuhRun })
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		view := ansi.Strip(form.View())
		*forms = append(*forms, view)
		if strings.Contains(view, "[1/3] Clé Albert API") {
			field := form.GetFocusedField()
			field.Focus()
			for _, r := range "synthetic-test-key" {
				field.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
		}
		return nil
	}

	var code int
	var err error
	stdout := captureStdout(t, func() {
		code, err = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if code != 0 || err != nil {
		t.Fatalf("combinedFirstRun = (%d, %v)", code, err)
	}
	// Key screen header and links must be rendered inside Huh (so they clear on submit), never left on stdout.
	sawKeyForm := false
	for _, view := range *forms {
		if strings.Contains(view, "[1/3] Clé Albert API") && strings.Contains(view, "albert.playground.etalab.gouv.fr") {
			sawKeyForm = true
		}
	}
	if !sawKeyForm {
		t.Fatalf("expected key screen header inside Huh form, forms=%v", *forms)
	}
	for _, leaked := range []string{"albert.playground.etalab.gouv.fr", "✅ Clé valide.", "déjà enregistrée"} {
		if strings.Contains(stdout, leaked) {
			t.Fatalf("step [1/3] leaked %q to stdout instead of clearing:\n%s", leaked, stdout)
		}
	}
	for _, want := range []string{"[2/3] Modèles :", "✅"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected checked step line %q in stdout:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Bienvenue") {
		t.Fatalf("stdout must not print a welcome line:\n%s", stdout)
	}
}

// TestCombinedFirstRunSaysSavedKeyIsReused pins #771: a key already stored on
// this machine is reused with one line naming the platform, never silently.
func TestCombinedFirstRunSaysSavedKeyIsReused(t *testing.T) {
	root := initTestProject(t)
	_, forms, _ := stubCombinedRunEnvironment(t, false) // every key reads as stored
	origChoose, origModels := firstRunChoosePlatformsFn, firstRunChooseModelsFn
	t.Cleanup(func() { firstRunChoosePlatformsFn, firstRunChooseModelsFn = origChoose, origModels })
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	firstRunChooseModelsFn = func(_ []codebox.InferenceProvider, _ []string, _ string) ([]string, string, error) {
		return []string{"deepseek-ai/DeepSeek-V4-Flash-0731"}, "albert/deepseek-v4-flash", nil
	}
	var code int
	var err error
	stdout := captureStdout(t, func() {
		code, err = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if code != 0 || err != nil {
		t.Fatalf("combinedFirstRun = (%d, %v)", code, err)
	}
	const line = "Clé Albert API (État) déjà enregistrée sur ce poste : réutilisée."
	if n := strings.Count(stdout, line); n != 1 {
		t.Fatalf("want %q exactly once, got %d in:\n%s", line, n, stdout)
	}
	for _, view := range *forms {
		if strings.Contains(view, "Clé Albert API") {
			t.Fatalf("a stored key must not be asked again:\n%s", view)
		}
	}
}

func TestCombinedFirstRunSavesInitialModelsAndSkipsPickerOnNextProject(t *testing.T) {
	project1 := initTestProject(t)
	project2 := initTestProject(t)
	_, _, initOpts1 := stubCombinedRunEnvironment(t, false)
	origChoose := firstRunChoosePlatformsFn
	origModels := firstRunChooseModelsFn
	t.Cleanup(func() {
		firstRunChoosePlatformsFn = origChoose
		firstRunChooseModelsFn = origModels
	})
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return current, nil
	}
	pickerCalls := 0
	firstRunChooseModelsFn = func(_ []codebox.InferenceProvider, _ []string, _ string) ([]string, string, error) {
		pickerCalls++
		return []string{"deepseek-ai/DeepSeek-V4-Flash-0731", "openai/gpt-oss-120b"}, "albert/gpt-oss-120b", nil
	}

	// Project 1 (fresh machine): asks models once and persists them to UserSettings.
	if code, err := combinedFirstRun(initOptions{Root: project1, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(""))); code != 0 || err != nil {
		t.Fatalf("project1 combinedFirstRun = (%d, %v)", code, err)
	}
	if pickerCalls != 1 {
		t.Fatalf("project1 pickerCalls = %d, want 1", pickerCalls)
	}
	if len(initOpts1.Models) != 2 || initOpts1.DefaultModel != "albert/gpt-oss-120b" {
		t.Fatalf("project1 initOpts models = %v default = %q", initOpts1.Models, initOpts1.DefaultModel)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	us, err := codebox.ReadUserSettings(codebox.DefaultFS, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(us.Models) != 2 || us.DefaultModel != "albert/gpt-oss-120b" {
		t.Fatalf("fresh machine UserSettings did not save chosen models: %+v", us)
	}

	// Project 2 (reusing Albert key on same machine): skips model picker and inherits saved models.
	var initOpts2 initOptions
	combinedFirstRunInitFn = func(opts initOptions, _ *bufio.Reader, _ bool) (int, error) {
		initOpts2 = opts
		return 0, nil
	}
	setupCompletedFn = func() (bool, error) { return true, nil }
	if code, err := combinedFirstRun(initOptions{Root: project2, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader(""))); code != 0 || err != nil {
		t.Fatalf("project2 combinedFirstRun = (%d, %v)", code, err)
	}
	if pickerCalls != 1 {
		t.Fatalf("project2 re-asked model picker when key and saved models were reused: pickerCalls=%d", pickerCalls)
	}
	if len(initOpts2.Models) != 2 || initOpts2.DefaultModel != "albert/gpt-oss-120b" {
		t.Fatalf("project2 did not inherit saved models: models=%v default=%q", initOpts2.Models, initOpts2.DefaultModel)
	}
}

func TestRunSuppressesDotenvWarningAcrossCommands(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	const probeKey = "CODEBOX_MODEL"
	if _, present := os.LookupEnv(probeKey); present {
		t.Skipf("%s is set in this environment; absence check needs it unset", probeKey)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(probeKey+"=from-dotenv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	origHost := detectHostResourcesFn
	origTTY := initTTYFn
	origStdoutTTY := initStdoutTTYFn
	origCombined := combinedFirstRunFn
	t.Cleanup(func() {
		detectHostResourcesFn = origHost
		initTTYFn = origTTY
		initStdoutTTYFn = origStdoutTTY
		combinedFirstRunFn = origCombined
	})
	detectHostResourcesFn = func() (codebox.HostResources, error) {
		return codebox.HostResources{CPUs: 8, MemoryMB: 16384}, nil
	}

	// `codebox init` must not emit a .env warning or apply .env implicitly.
	var code int
	stderr := captureStderr(t, func() {
		_ = captureStdout(t, func() {
			code, err = run([]string{"init", "--root", root, "--yes"})
		})
	})
	if err != nil || code != 0 {
		t.Fatalf("run(init --yes) = %d, %v", code, err)
	}
	if strings.Contains(stderr, "n'a pas été lu") || strings.Contains(stderr, "auth add albert") {
		t.Fatalf("codebox init must not emit .env warning: %q", stderr)
	}
	if value, present := os.LookupEnv(probeKey); present {
		t.Fatalf(".env must never be applied implicitly, got %s=%q", probeKey, value)
	}

	// Launching `codebox` on an unconfigured project must not warn about .env.
	fresh := initTestProject(t)
	if err := os.WriteFile(filepath.Join(fresh, ".env"), []byte(probeKey+"=from-dotenv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(fresh); err != nil {
		t.Fatal(err)
	}
	rPipe, wPipe, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	origStdin := os.Stdin
	os.Stdin = rPipe
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = rPipe.Close()
		_ = wPipe.Close()
	})
	_ = wPipe.Close()
	stderr = captureStderr(t, func() {
		_ = captureStdout(t, func() {
			_, _ = run([]string{})
		})
	})
	if strings.Contains(stderr, "n'a pas été lu") || strings.Contains(stderr, "auth add albert") {
		t.Fatalf("launching unconfigured project must not emit .env warning: %q", stderr)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	// Regular commands on a configured project must stay silent about .env (#561).
	stderr = captureStderr(t, func() {
		_ = captureStdout(t, func() {
			code, err = run([]string{"trust", "status"})
		})
	})
	if err != nil || code != 0 {
		t.Fatalf("run(trust status) = %d, %v", code, err)
	}
	if strings.Contains(stderr, "n'a pas été lu") || strings.Contains(stderr, "auth add albert") {
		t.Fatalf("regular commands must not emit .env warning (#561), got: %q", stderr)
	}
}

// stubProviderCatalogueJSON serves a platform's raw /models answer and routes
// the setup catalogue loader through the real parser (no key involved).
func stubProviderCatalogueJSON(t *testing.T, body string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	catalogue := setupProviderCatalogueFn
	setupProviderCatalogueFn = func(provider codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		provider.CatalogueURL = server.URL + "/models"
		return codebox.FetchProviderModels(context.Background(), server.Client(), provider, "")
	}
	t.Cleanup(func() { setupProviderCatalogueFn = catalogue })
}

// stubOfferedModels records the refs the model list offers and confirms the
// picker's initial state.
func stubOfferedModels(t *testing.T) *[]string {
	t.Helper()
	offered := &[]string{}
	picker := setupModelPickerRun
	setupModelPickerRun = func(initial setupModelPicker) (setupModelPicker, error) {
		for _, choice := range initial.choices {
			*offered = append(*offered, choice.Ref())
		}
		initial.done = true
		return initial, nil
	}
	t.Cleanup(func() { setupModelPickerRun = picker })
	return offered
}

// #760: Mistral labels every model "type": "base" and flags chat models with
// capabilities.completion_chat.
func TestPromptSetupModelsListsMistralChatModels(t *testing.T) {
	setupTestEnv(t)
	stubProviderCatalogueJSON(t, `{"object":"list","data":[
		{"id":"mistral-medium-latest","type":"base","capabilities":{"completion_chat":true}},
		{"id":"mistral-embed","type":"base","capabilities":{"completion_chat":false}}
	]}`)
	offered := stubOfferedModels(t)
	provider, err := codebox.ResolveProvider(codebox.ProviderSettings{Kind: codebox.ProviderMistral, Name: "Mistral AI"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := promptSetupModelsWithPrefix([]codebox.InferenceProvider{provider}, nil, "", "[2/3]", true); err != nil {
		t.Fatalf("Mistral model list: %v", err)
	}
	if !containsString(*offered, "mistral/mistral-medium-latest") {
		t.Fatalf("offered = %v, want the chat model mistral/mistral-medium-latest", *offered)
	}
	if containsString(*offered, "mistral/mistral-embed") {
		t.Fatalf("offered = %v, the embedding model must not be offered", *offered)
	}
}

// #760: EdenAI sends no "type" and marks chat models with "mode": "chat"; the
// first run shows the list instead of stopping before it.
func TestCombinedFirstRunShowsEdenAIModelList(t *testing.T) {
	root := initTestProject(t)
	stateDir, _, initOpts := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.CredentialKinds = []string{"openai-compatible:api.edenai.run"}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	stubProviderCatalogueJSON(t, `{"object":"list","data":[
		{"id":"openai/gpt-4o","mode":"chat"},
		{"id":"openai/text-embedding-3-small","mode":"embedding"}
	]}`)
	offered := stubOfferedModels(t)
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func([]codebox.SetupPlatform, *bufio.Reader, string) ([]codebox.SetupPlatform, error) {
		return []codebox.SetupPlatform{{
			Kind:          string(codebox.ProviderOpenAICompatible),
			Name:          "EdenAI",
			BaseURL:       "https://api.edenai.run/v3",
			CredentialRef: "openai-compatible:api.edenai.run",
		}}, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	code, err := combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	if err != nil || code != 0 {
		t.Fatalf("EdenAI first run = %d, %v; want the model list", code, err)
	}
	if strings.Join(*offered, ",") != "openai-compatible/openai/gpt-4o" {
		t.Fatalf("offered = %v, want only the chat model", *offered)
	}
	if initOpts.DefaultModel != "openai-compatible/openai/gpt-4o" {
		t.Fatalf("project default = %q, want the picked model", initOpts.DefaultModel)
	}
}

// #763 fixtures: a Scaleway platform whose saved base URL has a typo in its
// path (same host, so the stored key stays usable).
const (
	scalewayWrongURL = "https://api.scaleway.ai/v2"
	scalewayRightURL = "https://api.scaleway.ai/v1"
	scalewayRef      = "openai-compatible:api.scaleway.ai"
)

// stubScalewayCatalogue answers GET /models only under /v1: the typo URL gets
// a 404, like a platform without a models route at that path.
func stubScalewayCatalogue(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"mistral-small-3.2","mode":"chat"}]}`))
	}))
	t.Cleanup(server.Close)
	catalogue := setupProviderCatalogueFn
	setupProviderCatalogueFn = func(provider codebox.InferenceProvider) ([]codebox.CatalogueModel, error) {
		provider.CatalogueURL = server.URL + strings.TrimPrefix(provider.BaseURL, "https://api.scaleway.ai") + "/models"
		return codebox.FetchProviderModels(context.Background(), server.Client(), provider, "")
	}
	t.Cleanup(func() { setupProviderCatalogueFn = catalogue })
}

// replaceFocusedInput clears the focused huh input and types value into it.
func replaceFocusedInput(form *huh.Form, value string) {
	field := form.GetFocusedField()
	for range 200 {
		field.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range value {
		field.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	field.Blur()
}

// stubScalewayForms answers the #763 screens: "Modifier" on the resume
// screen, and the corrected URL on the endpoint screen.
func stubScalewayForms(t *testing.T, forms *[]string) {
	t.Helper()
	run := huhRun
	t.Cleanup(func() { huhRun = run })
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
		view := ansi.Strip(form.View())
		*forms = append(*forms, view)
		switch {
		case strings.Contains(view, "Reprise de la configuration"):
			form.GetFocusedField().Update(tea.KeyPressMsg{Code: tea.KeyDown})
		case strings.Contains(view, "URL de base"):
			form.NextField()
			replaceFocusedInput(form, scalewayRightURL)
		}
		return nil
	}
	tty := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	t.Cleanup(func() { stdinIsTTYFn = tty })
}

// capPlatformSteps fails the run instead of looping when the URL is never
// corrected (the unfixed #763 behavior).
func capPlatformSteps(t *testing.T) *int {
	t.Helper()
	calls := 0
	choose := firstRunChoosePlatformsFn
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		calls++
		if calls > 3 {
			return nil, errors.New("abandon de test : l'URL n'a jamais été redemandée")
		}
		if len(current) == 0 || current[0].Kind != string(codebox.ProviderOpenAICompatible) {
			return []codebox.SetupPlatform{{Kind: string(codebox.ProviderOpenAICompatible), Name: "Scaleway", BaseURL: scalewayWrongURL, CredentialRef: scalewayRef}}, nil
		}
		return current, nil
	}
	t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
	return &calls
}

// #763: a resumed run shows the saved platform name and URL, and "Modifier"
// lets the user fix the URL before continuing.
func TestCombinedFirstRunResumeShowsSavedURLAndModifierFixesIt(t *testing.T) {
	root := initTestProject(t)
	stateDir, forms, initOpts := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.Stage = codebox.StageCredential
	j.CredentialKinds = []string{scalewayRef}
	j.Platforms = []codebox.SetupPlatform{{Kind: string(codebox.ProviderOpenAICompatible), Name: "Scaleway", BaseURL: scalewayWrongURL, CredentialRef: scalewayRef}}
	// #793: the run was interrupted in this project.
	if j.Root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	stubScalewayCatalogue(t)
	stubScalewayForms(t, forms)
	capPlatformSteps(t)
	offered := stubOfferedModels(t)

	var code int
	var runErr error
	stdout := captureStdout(t, func() {
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if runErr != nil || code != 0 {
		t.Fatalf("resumed run = %d, %v", code, runErr)
	}
	// "Modifier" fixes the URL before any catalogue check fails.
	if strings.Contains(stdout, "ne répond pas") {
		t.Fatalf("the URL was fixed by the unreachable-URL path, not by Modifier:\n%s", stdout)
	}
	sawResume := false
	for _, view := range *forms {
		if strings.Contains(view, "Reprise de la configuration") {
			sawResume = true
			for _, want := range []string{"Scaleway", scalewayWrongURL, "Continuer", "Modifier"} {
				if !strings.Contains(view, want) {
					t.Errorf("resume screen missing %q:\n%s", want, view)
				}
			}
		}
	}
	if !sawResume {
		t.Fatalf("a resumed run must show the saved platforms, forms=%v", *forms)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].BaseURL != scalewayRightURL {
		t.Fatalf("project providers = %+v, want the corrected URL %s", initOpts.Providers, scalewayRightURL)
	}
	if strings.Join(*offered, ",") != "openai-compatible/mistral-small-3.2" {
		t.Fatalf("offered = %v, want the corrected URL's catalogue", *offered)
	}
}

// #763: a URL that does not answer GET /models is reported and asked again;
// the corrected URL is the one kept.
func TestCombinedFirstRunUnreachableURLIsAskedAgain(t *testing.T) {
	root := initTestProject(t)
	stateDir, forms, initOpts := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.CredentialKinds = []string{scalewayRef}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	stubScalewayCatalogue(t)
	stubScalewayForms(t, forms)
	capPlatformSteps(t)
	offered := stubOfferedModels(t)

	var code int
	var runErr error
	stdout := captureStdout(t, func() {
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if runErr != nil || code != 0 {
		t.Fatalf("run = %d, %v\n%s", code, runErr, stdout)
	}
	// #791: the error shows on the URL screen itself.
	sawEndpoint := false
	for _, view := range *forms {
		sawEndpoint = sawEndpoint || (strings.Contains(view, "URL de base") && strings.Contains(view, "ne répond pas à GET /models"))
	}
	if !sawEndpoint {
		t.Fatalf("the URL must be asked again with the error on its screen, forms=%v", *forms)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].BaseURL != scalewayRightURL {
		t.Fatalf("project providers = %+v, want the corrected URL %s", initOpts.Providers, scalewayRightURL)
	}
	if strings.Join(*offered, ",") != "openai-compatible/mistral-small-3.2" {
		t.Fatalf("offered = %v, want the corrected URL's catalogue", *offered)
	}
}

// #763: a non-interactive stdin stops on an unreachable URL instead of looping.
func TestCombinedFirstRunUnreachableURLStopsWithoutTTY(t *testing.T) {
	root := initTestProject(t)
	stateDir, forms, _ := stubCombinedRunEnvironment(t, false)
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.CredentialKinds = []string{scalewayRef}
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
	stubScalewayCatalogue(t)
	stubScalewayForms(t, forms)
	stdinIsTTYFn = func() bool { return false }
	calls := capPlatformSteps(t)
	stubOfferedModels(t)

	code, runErr := combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	if code == 0 || runErr == nil || !strings.Contains(runErr.Error(), "l'URL "+scalewayWrongURL+" ne répond pas à GET /models") {
		t.Fatalf("run = %d, %v; want the unreachable URL error", code, runErr)
	}
	if *calls != 1 {
		t.Fatalf("platform step ran %d times, want 1 (no loop without a terminal)", *calls)
	}
}

// #763: Esc on the URL field goes back to the name field.
func TestPromptProviderEndpointEscGoesBackToName(t *testing.T) {
	wizard, run := wizardHuhFn, huhRun
	t.Cleanup(func() { wizardHuhFn, huhRun = wizard, run })
	wizardHuhFn = func() bool { return true }
	checked := false
	huhRun = func(form *huh.Form) error {
		form.Init()
		form.NextField()
		urlField := form.GetFocusedField()
		if !strings.Contains(ansi.Strip(urlField.View()), "URL de base") {
			t.Fatalf("second field is not the URL:\n%s", urlField.View())
		}
		_, cmd := urlField.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if cmd == nil {
			t.Fatal("Esc on the URL field did nothing")
		}
		msg := cmd()
		if msg != huh.PrevField() {
			t.Fatalf("Esc on the URL field = %T, want the previous-field message", msg)
		}
		form.Update(msg)
		if view := ansi.Strip(form.GetFocusedField().View()); !strings.Contains(view, "Nom de la plateforme") {
			t.Fatalf("Esc must focus the name field, got:\n%s", view)
		}
		checked = true
		return nil
	}
	if _, err := promptProviderEndpoint(bufio.NewReader(strings.NewReader("")), codebox.InferenceProvider{
		Kind: codebox.ProviderOpenAICompatible, Name: "Scaleway", BaseURL: scalewayRightURL,
	}, ""); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("endpoint form was not shown")
	}
}

// #763: Esc on an OpenAI-compatible key goes back to the URL form, prefilled
// with the typed URL; the corrected URL is the one validated and kept.
func TestCombinedFirstRunEscOnKeyGoesBackToURL(t *testing.T) {
	root := initTestProject(t)
	_, forms, initOpts := stubCombinedRunEnvironment(t, false)
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool { return false }
	stubScalewayCatalogue(t)
	capPlatformSteps(t)
	stubOfferedModels(t)
	tty := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	t.Cleanup(func() { stdinIsTTYFn = tty })
	store := &fakeSetupStore{}
	var probed []string
	wizard := newSetupWizardFn
	t.Cleanup(func() { newSetupWizardFn = wizard })
	newSetupWizardFn = func(fs codebox.FS, stateDir string, _ bool, _ func(context.Context, string) error, _ func(context.Context) error) codebox.SetupWizard {
		return codebox.SetupWizard{
			FS: fs, StateDir: stateDir,
			Store: func(context.Context) (codebox.SetupStore, error) { return store, nil },
			ValidateProvider: func(_ context.Context, provider codebox.InferenceProvider, _ string) codebox.CredentialProbe {
				probed = append(probed, provider.BaseURL)
				return codebox.CredentialProbe{}
			},
		}
	}
	keyForms, urlForms := 0, 0
	run := huhRun
	t.Cleanup(func() { huhRun = run })
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
		view := ansi.Strip(form.View())
		*forms = append(*forms, view)
		switch {
		case strings.Contains(view, "Clé Scaleway"):
			keyForms++
			if !strings.Contains(view, "Échap : revenir à l'URL.") {
				t.Errorf("key screen missing the Esc hint:\n%s", view)
			}
			field := form.GetFocusedField()
			if keyForms == 1 {
				_, cmd := field.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
				if cmd != nil {
					form.Update(cmd())
				}
				return nil
			}
			for _, r := range "synthetic-test-key" {
				field.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			field.Blur()
		case strings.Contains(view, "URL de base"):
			urlForms++
			if !strings.Contains(view, scalewayWrongURL) {
				t.Errorf("URL form must be prefilled with the typed URL:\n%s", view)
			}
			form.NextField()
			replaceFocusedInput(form, scalewayRightURL)
		}
		return nil
	}

	var code int
	var runErr error
	stdout := captureStdout(t, func() {
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if runErr != nil || code != 0 {
		t.Fatalf("run = %d, %v\n%s", code, runErr, stdout)
	}
	if keyForms != 2 || urlForms != 1 {
		t.Fatalf("key forms = %d, URL forms = %d; want Esc on the key to show the URL once, then the key again", keyForms, urlForms)
	}
	if strings.Join(probed, ",") != scalewayRightURL {
		t.Fatalf("key validated against %v, want only the corrected URL", probed)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].BaseURL != scalewayRightURL {
		t.Fatalf("project providers = %+v, want the corrected URL %s", initOpts.Providers, scalewayRightURL)
	}
	if _, ok := store.puts[codebox.CredentialKind(scalewayRef)]; !ok || len(store.puts) != 1 {
		t.Fatalf("%d keys stored, want one under %s", len(store.puts), scalewayRef)
	}
}

// #790: "Non" to "Reprendre la configuration de ce poste ?" starts step [1/3]
// from Albert only, as on a first run. The other known platforms stay listed,
// unticked, and keep their saved details when ticked again.
func TestDecliningMachineSetupTicksAlbertOnly(t *testing.T) {
	clearLaunchChoiceEnv(t)
	root := initTestProject(t) // answers "Non" to the reuse question
	_, forms, initOpts := stubCombinedRunEnvironment(t, true)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		DefaultModel:  "mistral/mistral-large-latest",
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderAlbert},
			{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"},
			{Kind: codebox.ProviderOpenAICompatible, Name: "Scaleway", BaseURL: "https://api.scaleway.ai/v1", CredentialRef: "openai-compatible:api.scaleway.ai"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	origChoose, origModels, origCatalogue := firstRunChoosePlatformsFn, firstRunChooseModelsFn, setupProviderCatalogueFn
	t.Cleanup(func() {
		firstRunChoosePlatformsFn, firstRunChooseModelsFn, setupProviderCatalogueFn = origChoose, origModels, origCatalogue
	})
	setupProviderCatalogueFn = func(codebox.InferenceProvider) ([]codebox.CatalogueModel, error) { return nil, nil }
	var checklist string
	firstRunChoosePlatformsFn = func(current []codebox.SetupPlatform, in *bufio.Reader, title string) ([]codebox.SetupPlatform, error) {
		chosen, err := origChoose(current, in, title)
		checklist = (*forms)[len(*forms)-1]
		if setupPlatformsContain(chosen, codebox.ProviderMistral) {
			return chosen, err
		}
		// The user also ticks Mistral again.
		return append(chosen, codebox.SetupPlatform{Kind: string(codebox.ProviderMistral)}), err
	}
	firstRunChooseModelsFn = func([]codebox.InferenceProvider, []string, string) ([]string, string, error) {
		return []string{"albert/deepseek-v4-flash"}, "albert/deepseek-v4-flash", nil
	}
	var configured bool
	stdout := captureStdout(t, func() {
		configured, _, err = offerProjectInitWithReader(root, parsedArgs{action: "attach"}, bufio.NewReader(strings.NewReader("")), true)
	})
	if err != nil || !configured {
		t.Fatalf("offer = %v, %v\n%s", configured, err, stdout)
	}
	ticked := regexp.MustCompile(`✓ (\S+ \S+)`).FindAllStringSubmatch(checklist, -1)
	if len(ticked) != 1 || ticked[0][1] != "Albert API" {
		t.Fatalf("ticked = %v, want Albert API only:\n%s", ticked, checklist)
	}
	for _, label := range []string{"Mistral AI", "Compatible OpenAI"} {
		if !strings.Contains(checklist, label) {
			t.Fatalf("%s must stay listed:\n%s", label, checklist)
		}
	}
	if len(initOpts.Providers) != 2 || initOpts.Providers[1].Kind != codebox.ProviderMistral || initOpts.Providers[1].CredentialRef != "mistral:api.mistral.ai" {
		t.Fatalf("project providers = %+v, want Albert then Mistral with its saved key", initOpts.Providers)
	}
}

// #791: a 404 on /models after the key is typed returns to the URL screen
// with the error shown there; the corrected URL on the same host is checked
// with the key already typed, which is not asked again.
func TestCombinedFirstRunIncompatibleURLShowsErrorOnURLScreenAndKeepsKey(t *testing.T) {
	root := initTestProject(t)
	_, forms, initOpts := stubCombinedRunEnvironment(t, false)
	setupCredentialPresentFn = func(context.Context, codebox.CredentialKind) bool { return false }
	stubScalewayCatalogue(t)
	capPlatformSteps(t)
	stubOfferedModels(t)
	tty := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	t.Cleanup(func() { stdinIsTTYFn = tty })
	store := &fakeSetupStore{}
	var probed []string
	wizard := newSetupWizardFn
	t.Cleanup(func() { newSetupWizardFn = wizard })
	newSetupWizardFn = func(fs codebox.FS, stateDir string, _ bool, _ func(context.Context, string) error, _ func(context.Context) error) codebox.SetupWizard {
		return codebox.SetupWizard{
			FS: fs, StateDir: stateDir,
			Store: func(context.Context) (codebox.SetupStore, error) { return store, nil },
			ValidateProvider: func(_ context.Context, provider codebox.InferenceProvider, key string) codebox.CredentialProbe {
				probed = append(probed, provider.BaseURL+" "+key)
				if provider.BaseURL == scalewayWrongURL {
					// What the real probe answers to a 404 on /models.
					return codebox.CredentialProbe{Incompatible: true, Detail: "HTTP 404 : aucune route de modèles à cette URL de base"}
				}
				return codebox.CredentialProbe{}
			},
		}
	}
	keyForms := 0
	var urlViews []string
	run := huhRun
	t.Cleanup(func() { huhRun = run })
	huhRun = func(form *huh.Form) error {
		form.Init()
		_, _ = form.Update(tea.WindowSizeMsg{Width: 400, Height: 60})
		view := ansi.Strip(form.View())
		*forms = append(*forms, view)
		switch {
		case strings.Contains(view, "Clé Scaleway"):
			keyForms++
			if strings.Contains(view, "n'est pas un catalogue") {
				t.Errorf("the URL error must not wait for the key screen:\n%s", view)
			}
			field := form.GetFocusedField()
			for _, r := range "synthetic-test-key" {
				field.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			field.Blur()
		case strings.Contains(view, "URL de base"):
			urlViews = append(urlViews, view)
			form.NextField()
			replaceFocusedInput(form, scalewayRightURL)
		}
		return nil
	}

	var code int
	var runErr error
	stdout := captureStdout(t, func() {
		code, runErr = combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if runErr != nil || code != 0 {
		t.Fatalf("run = %d, %v\n%s", code, runErr, stdout)
	}
	if len(urlViews) != 1 || !strings.Contains(urlViews[0], "n'est pas un catalogue de modèles compatible OpenAI") || !strings.Contains(urlViews[0], "HTTP 404") {
		t.Fatalf("want one URL screen showing the 404 error, got %q", urlViews)
	}
	if keyForms != 1 {
		t.Fatalf("key forms = %d, want the key typed once", keyForms)
	}
	if want := scalewayWrongURL + " synthetic-test-key," + scalewayRightURL + " synthetic-test-key"; strings.Join(probed, ",") != want {
		t.Fatalf("probed = %v, want %s", probed, want)
	}
	if store.puts[codebox.CredentialKind(scalewayRef)] != "synthetic-test-key" || len(store.puts) != 1 {
		t.Fatalf("stored = %d keys, want the typed key once under %s", len(store.puts), scalewayRef)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].BaseURL != scalewayRightURL {
		t.Fatalf("project providers = %+v, want the corrected URL %s", initOpts.Providers, scalewayRightURL)
	}
}

// writeInterruptedJournal leaves the journal of a 'codebox init' interrupted
// in another project (or, with an empty root, by an older version): Mistral
// was chosen but its key not typed yet, so the entry has no key reference.
func writeInterruptedJournal(t *testing.T, stateDir, root string) {
	t.Helper()
	j, err := codebox.ReadSetupJournal(codebox.DefaultFS, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j.Stage = codebox.StageCredential
	j.Platforms = []codebox.SetupPlatform{{Kind: string(codebox.ProviderMistral)}}
	j.Root = root
	if err := codebox.WriteSetupJournal(codebox.DefaultFS, stateDir, j); err != nil {
		t.Fatal(err)
	}
}

// #793: a journal written by a run interrupted in project A, or by an older
// version that did not record the project, is never offered in project B.
func TestCombinedFirstRunDoesNotOfferAnotherProjectsJournal(t *testing.T) {
	for _, origin := range []string{"another project", "no recorded project"} {
		t.Run(origin, func(t *testing.T) {
			root := initTestProject(t)
			stateDir, forms, initOpts := stubCombinedRunEnvironment(t, true)
			other := ""
			if origin == "another project" {
				other = t.TempDir()
			}
			writeInterruptedJournal(t, stateDir, other)
			var current []codebox.SetupPlatform
			choose := firstRunChoosePlatformsFn
			t.Cleanup(func() { firstRunChoosePlatformsFn = choose })
			firstRunChoosePlatformsFn = func(c []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
				current = c
				return []codebox.SetupPlatform{{Kind: string(codebox.ProviderAlbert)}}, nil
			}
			code, err := combinedFirstRun(initOptions{Root: root, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
			if err != nil || code != 0 {
				t.Fatalf("run = %d, %v", code, err)
			}
			for _, view := range *forms {
				if strings.Contains(view, "Reprise de la configuration") {
					t.Fatalf("the other run's journal was offered here:\n%s", view)
				}
			}
			if setupPlatformsContain(current, codebox.ProviderMistral) {
				t.Fatalf("the checklist started from the other run's platforms: %+v", current)
			}
			if len(initOpts.Providers) != 1 || initOpts.Providers[0].Kind != codebox.ProviderAlbert {
				t.Fatalf("project providers = %+v", initOpts.Providers)
			}
		})
	}
}

// #793: "Remplacer la configuration ?" → Oui on a Mistral project reuses the
// saved Mistral key with the #771 line, even when a run interrupted in
// another project left Mistral in the journal without a key reference.
func TestCombinedFirstRunReplaceReusesSavedMistralKey(t *testing.T) {
	root := initTestProject(t)
	stateDir, forms, initOpts := stubCombinedRunEnvironment(t, true)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8, Model: "mistral/mistral-large-latest", Models: []string{"mistral/mistral-large-latest"},
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"}},
	}); err != nil {
		t.Fatal(err)
	}
	writeInterruptedJournal(t, stateDir, t.TempDir())
	setupCredentialPresentFn = func(_ context.Context, kind codebox.CredentialKind) bool {
		return kind == "mistral:api.mistral.ai"
	}
	choose, models := firstRunChoosePlatformsFn, firstRunChooseModelsFn
	t.Cleanup(func() { firstRunChoosePlatformsFn, firstRunChooseModelsFn = choose, models })
	firstRunChoosePlatformsFn = func(c []codebox.SetupPlatform, _ *bufio.Reader, _ string) ([]codebox.SetupPlatform, error) {
		return c, nil
	}
	firstRunChooseModelsFn = func([]codebox.InferenceProvider, []string, string) ([]string, string, error) {
		return []string{"mistral/mistral-large-latest"}, "mistral/mistral-large-latest", nil
	}
	var code int
	var err error
	stdout := captureStdout(t, func() {
		code, err = combinedFirstRun(initOptions{Root: root, Replace: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")))
	})
	if err != nil || code != 0 {
		t.Fatalf("replace run = %d, %v\n%s", code, err, stdout)
	}
	for _, view := range *forms {
		if strings.Contains(view, "Clé Mistral AI") {
			t.Fatalf("the saved Mistral key was asked again:\n%s", view)
		}
	}
	if !strings.Contains(stdout, "Clé Mistral AI déjà enregistrée sur ce poste : réutilisée.") {
		t.Fatalf("missing the #771 reuse line:\n%s", stdout)
	}
	if len(initOpts.Providers) != 1 || initOpts.Providers[0].CredentialRef != "mistral:api.mistral.ai" {
		t.Fatalf("project providers = %+v", initOpts.Providers)
	}
}

// #793: replacing a Mistral project with Albert checks the model with the
// machine's Albert platform, saved before the new manifest is written,
// instead of warning that no Albert credential can read the catalogue.
func TestCatalogueKeyUsesMachineAlbertWhenReplacingAMistralProject(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		SchemaVersion: 8,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"}},
	}); err != nil {
		t.Fatal(err)
	}
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"},
			{Kind: codebox.ProviderAlbert},
		},
	}); err != nil {
		t.Fatal(err)
	}
	provider, err := albertProviderForCatalogueAt(root)
	if err != nil || provider.Kind != codebox.ProviderAlbert {
		t.Fatalf("catalogue platform = %+v, %v; want the machine's Albert", provider, err)
	}

	// The same plumbing still refuses when no Albert platform exists at all.
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		SchemaVersion: 2,
		Providers:     []codebox.ProviderSettings{{Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := albertProviderForCatalogueAt(root); err == nil {
		t.Fatal("no Albert platform anywhere must still be reported")
	}
}
