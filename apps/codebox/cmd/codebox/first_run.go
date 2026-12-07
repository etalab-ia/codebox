package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/huh/v2"
	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// combinedFirstRunInitFn is the project plan/apply seam. Tests replace it to
// verify orchestration without touching a project or the host credential store.
var combinedFirstRunInitFn = initRun
var combinedFirstRunFn = combinedFirstRun

var firstRunChoosePlatformsFn = chooseSetupPlatformsWithTitle
var newSetupWizardFn = newSetupWizard

// firstRunChooseModelsFn runs the per-project model selection inside step [2/3].
// Tests can stub it independently of setupModelPickerRun when needed.
var firstRunChooseModelsFn = func(providers []codebox.InferenceProvider, current []string, currentDefault string) ([]string, string, error) {
	models, defaultModel, _, err := promptSetupModelsWithPrefix(providers, current, currentDefault, "[2/3]", true)
	return models, defaultModel, err
}

// combinedFirstRun runs the three-step first run: [1/3] provider and key,
// [2/3] models, [3/3] skills (the skills step belongs to initRun). GitHub and
// advanced settings are conditional, not additional default steps.
func combinedFirstRun(opts initOptions, in *bufio.Reader) (int, error) {
	if !wizardHuhFn() {
		return 1, fmt.Errorf("le premier parcours interactif utilise un terminal ; en script, fournissez les options nécessaires et --yes, sans réponses sur stdin")
	}
	if err := firstRunWelcome(opts.Root); err != nil {
		return 1, err
	}

	ctx := context.Background()
	fs := codebox.DefaultFS
	stateDir := codebox.DefaultStateDir()
	j, err := codebox.ReadSetupJournal(fs, stateDir)
	if err != nil {
		return 1, err
	}
	completed, err := setupCompletedFn()
	if err != nil {
		return 1, err
	}
	if !completed && j.Stage == codebox.StagePreflight && len(j.CredentialKinds) == 0 && j.GitName == "" {
		res := setupPreflightFn(ctx)
		j.Preflight = res
		if res.Fatal {
			fmt.Println("Ce poste ne peut pas exécuter la sandbox de codebox :")
			printPreflight(res)
			_ = codebox.WriteSetupJournal(fs, stateDir, j)
			return 1, fmt.Errorf("installation interrompue : corrigez les points ci-dessus, puis relancez 'codebox'")
		}
		j.Stage = codebox.StageCredential
		if err := codebox.WriteSetupJournal(fs, stateDir, j); err != nil {
			return 1, err
		}
	}

	w := newSetupWizardFn(fs, stateDir, j.StoreKind == "file", nil, nil)
	providersCollected := !opts.Set["providers"]
	anyKeyAdded := false
	dropLocal := false
	var resolvedMachineProviders []codebox.InferenceProvider
	var defaultProviders []codebox.InferenceProvider
	modelsPicked := false
	hadLocal := false
	// #763: an interrupted run shows its saved platforms before resuming, and
	// "Modifier" or an unreachable URL asks for the endpoint again.
	resumed := len(j.Platforms) > 0
	editEndpoints := false
	for {
		if providersCollected {
			current, err := firstRunProviderDefaults(ctx, opts, &j)
			if err != nil {
				return 1, err
			}
			// A second pass reads the first pass's journal: keep the original.
			hadLocal = hadLocal || setupPlatformsContain(current, codebox.ProviderLocal)
			askPlatforms := true
			if resumed {
				resumed = false
				keep, err := setupResumePlatformsFn(current, in, stateDir)
				if err != nil {
					return 1, err
				}
				askPlatforms, editEndpoints = !keep, !keep
			}
			chosen := current
			if askPlatforms {
				chosen, err = firstRunChoosePlatformsFn(current, in, "[1/3] Provider et clé")
				if err != nil {
					return 1, err
				}
			}
			if editEndpoints {
				editEndpoints = false
				if err := firstRunEditEndpoints(in, chosen); err != nil {
					return 1, err
				}
			}
			providers, added, err := setupSelectedPlatformStageWithOptions(ctx, w, in, j.StoreKind == "file", &j, fs, stateDir, chosen, firstRunProviderKeyScreenHeader, true)
			if err != nil {
				return 1, err
			}
			anyKeyAdded = anyKeyAdded || added
			j.SetPlatforms(providers)
			if err := codebox.WriteSetupJournal(fs, stateDir, j); err != nil {
				return 1, err
			}
			opts.Providers = providerSettingsOf(providers)
			opts.Set["providers"] = true

			dropLocal = (opts.Set["local-server"] && isClearLocalServerValue(opts.LocalServer)) ||
				(opts.Replace && hadLocal && !providersContain(providers, codebox.ProviderLocal))
			machineProviders := mergeFirstRunMachineProvidersWithOptions(providers, dropLocal)
			resolvedMachineProviders, err = codebox.ResolveProviders(machineProviders)
			if err != nil {
				return 1, err
			}
		}

		providerAnswers, err := resolveInitProviders(opts, codebox.InitAnswers{
			Root:                opts.Root,
			Providers:           append([]codebox.ProviderSettings(nil), opts.Providers...),
			LocalServerApproved: providersCollected && providersContain(resolvedMachineProviders, codebox.ProviderLocal),
		})
		if err != nil {
			return 1, err
		}
		opts.Providers = providerAnswers.Providers
		defaultProviders, err = codebox.ResolveProviders(opts.Providers)
		if err != nil {
			return 1, err
		}
		fmt.Printf("[1/3] Providers : %s ✅\n", formatFirstRunStep1Summary(defaultProviders))
		if !opts.Set["model"] {
			defaultModel, defaultErr := firstRunDefaultModel(opts.Root, defaultProviders)
			if defaultErr != nil {
				return 1, defaultErr
			} else if providersCollected {
				currentModels := firstRunModelDefaults(opts.Root, defaultProviders)
				reuseSavedModels := defaultModel != "" && !anyKeyAdded && !opts.Replace && len(currentModels) > 0 && providersHaveSavedModels(defaultProviders, currentModels)
				if reuseSavedModels {
					opts.Models = currentModels
					opts.Set["models"] = true
					opts.DefaultModel = defaultModel
				} else {
					if url, fetchErr := firstRunUnreachableEndpoint(defaultProviders); fetchErr != nil {
						if !stdinIsTTYFn() {
							return 1, fmt.Errorf("l'URL %s ne répond pas à GET /models (%v) ; corrigez-la puis relancez 'codebox'", url, fetchErr)
						}
						fmt.Printf("L'URL %s ne répond pas à GET /models (%v) : saisissez-la de nouveau.\n", url, fetchErr)
						editEndpoints = true
						continue
					}
					chosenModels, chosenDefault, pickErr := firstRunChooseModelsFn(defaultProviders, currentModels, defaultModel)
					if errors.Is(pickErr, errNoSetupModels) {
						// #760: an empty list sends the user back to the
						// platform step; this branch is interactive only.
						fmt.Printf("Aucun modèle de conversation n'est disponible sur %s : choisissez une autre plateforme ou vérifiez son URL.\n", formatFirstRunStep1Summary(defaultProviders))
						continue
					}
					if pickErr != nil {
						return 1, pickErr
					} else {
						opts.Models = chosenModels
						opts.Set["models"] = true
						opts.DefaultModel = chosenDefault
						modelsPicked = true
					}
				}
			} else if defaultModel == "" {
				// Platform given by flag, interactive run (#760): the user
				// picks in the same list as step [2/3]. There is no platform
				// step to go back to, so an empty list stops the run.
				chosenModels, chosenDefault, pickErr := firstRunChooseModelsFn(defaultProviders, firstRunModelDefaults(opts.Root, defaultProviders), "")
				if errors.Is(pickErr, errNoSetupModels) {
					return 1, fmt.Errorf("aucun modèle de conversation n'est disponible sur %s ; vérifiez la plateforme et son URL, ou choisissez un modèle avec --model", formatFirstRunStep1Summary(defaultProviders))
				}
				if pickErr != nil {
					return 1, pickErr
				}
				opts.Models = chosenModels
				opts.Set["models"] = true
				opts.DefaultModel = chosenDefault
			} else {
				opts.DefaultModel = defaultModel
			}
		}
		break
	}

	if providersCollected {
		existingUS, hasUS := currentUserSettings()
		saveModels := modelsPicked && (!hasUS || (len(existingUS.Models) == 0 && existingUS.DefaultModel == ""))
		saveDefault := ""
		var saveList []string
		if saveModels {
			saveDefault = opts.DefaultModel
			saveList = opts.Models
		} else if dropLocal {
			filtered, reconciledDefault, changed := reconcileUserModelsWithoutLocal(existingUS.Models, existingUS.DefaultModel, providerSettingsOf(resolvedMachineProviders))
			if changed {
				saveModels = true
				saveList = filtered
				saveDefault = reconciledDefault
				if saveDefault == "" && modelsPicked {
					saveDefault = opts.DefaultModel
					if len(saveList) == 0 {
						saveList = opts.Models
					}
				}
			}
		}
		if err := w.SaveSettings(saveDefault, saveList, saveModels, resolvedMachineProviders); err != nil {
			return 1, err
		}
	}

	activeModel := opts.Model
	if activeModel == "" {
		activeModel = opts.DefaultModel
	}
	fmt.Printf("[2/3] Modèles : %s ✅\n", formatFirstRunStep2Summary(defaultProviders, activeModel))

	opts.Combined = true
	code, err := combinedFirstRunInitFn(opts, in, true)
	if err != nil || code != 0 {
		return code, err
	}
	if providersCollected {
		if err := w.CompleteSetup(); err != nil {
			return 1, fmt.Errorf("le projet est configuré, mais l'état final du poste n'a pas pu être écrit : %w", err)
		}
	}
	return 0, nil
}

// firstRunEditEndpoints asks again for the name and URL of each chosen
// OpenAI-compatible platform, prefilled with the saved values (#763).
func firstRunEditEndpoints(in *bufio.Reader, platforms []codebox.SetupPlatform) error {
	for i := range platforms {
		if platforms[i].Kind != string(codebox.ProviderOpenAICompatible) {
			continue
		}
		resolved, err := promptProviderEndpoint(in, codebox.InferenceProvider{
			Kind: codebox.ProviderOpenAICompatible, Name: platforms[i].Name, BaseURL: platforms[i].BaseURL,
		})
		if err != nil {
			return err
		}
		if resolved.BaseURL != platforms[i].BaseURL {
			platforms[i].Verified = nil
		}
		platforms[i].Name, platforms[i].BaseURL = resolved.Name, resolved.BaseURL
		// The key is bound to the host: a new host asks for its own key.
		platforms[i].CredentialRef = codebox.ProviderCredentialRef(resolved)
	}
	return nil
}

// firstRunUnreachableEndpoint returns the first OpenAI-compatible base URL
// whose models listing cannot be read (#763). The key is never logged.
func firstRunUnreachableEndpoint(providers []codebox.InferenceProvider) (string, error) {
	for _, provider := range providers {
		if provider.Kind != codebox.ProviderOpenAICompatible {
			continue
		}
		if _, err := setupProviderCatalogueFn(provider); err != nil {
			return provider.BaseURL, err
		}
	}
	return "", nil
}

func setupPlatformsContain(platforms []codebox.SetupPlatform, kind codebox.ProviderKind) bool {
	for _, p := range platforms {
		if codebox.ProviderKind(p.Kind) == kind {
			return true
		}
	}
	return false
}

func providersHaveSavedModels(providers []codebox.InferenceProvider, saved []string) bool {
	if len(saved) == 0 {
		return false
	}
	for _, provider := range providers {
		found := false
		for _, raw := range saved {
			kind, id := codebox.ProviderModelID(raw)
			if kind == provider.Kind && id != "" {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// firstRunProviderNames returns the display name of each provider, falling
// back to its kind when the name is empty.
func firstRunProviderNames(providers []codebox.InferenceProvider) []string {
	names := make([]string, 0, len(providers))
	for _, provider := range providers {
		if strings.TrimSpace(provider.Name) != "" {
			names = append(names, provider.Name)
		} else {
			names = append(names, string(provider.Kind))
		}
	}
	return names
}

// formatFirstRunStep1Summary is the body of the checked "[1/3]" summary line.
func formatFirstRunStep1Summary(providers []codebox.InferenceProvider) string {
	names := firstRunProviderNames(providers)
	if len(names) == 0 {
		return "configuré"
	}
	return strings.Join(names, ", ")
}

func formatFirstRunStep2Summary(providers []codebox.InferenceProvider, defaultModel string) string {
	names := firstRunProviderNames(providers)
	parts := make([]string, 0, 2)
	if len(names) > 0 {
		parts = append(parts, strings.Join(names, ", "))
	}
	if strings.TrimSpace(defaultModel) != "" {
		parts = append(parts, initModelDisplayName(defaultModel))
	}
	if len(parts) == 0 {
		return "configuré"
	}
	return strings.Join(parts, " · ")
}

func firstRunWelcome(root string) error {
	if root == "" {
		root, _ = os.Getwd()
	} else if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	project := filepath.Base(filepath.Clean(root))
	if project == "." || project == string(filepath.Separator) || project == "" {
		project = root
	}
	displayRoot := root
	home, _ := os.UserHomeDir()
	inHome := home != "" && isSameDir(root, home)
	if inHome {
		displayRoot = "~"
	} else if home != "" {
		if rel, ok := relWithinDir(home, root); ok {
			displayRoot = filepath.Join("~", rel)
		}
	}
	if inHome {
		proceed := false
		err := huhRun(huh.NewForm(huh.NewGroup(
			huh.NewConfirm().
				Title("codebox : dossier personnel (~)").
				Description(fmt.Sprintf("Projet : %s\nDossier : %s\n\nAttention : vous êtes dans votre dossier personnel (~), pas dans un dossier de projet.\nPlacez-vous plutôt dans un dossier de projet ('cd mon-projet && codebox').\n\nContinuer quand même dans %s ?", project, displayRoot, displayRoot)).
				Affirmative("Oui").
				Negative("Non").
				Value(&proceed),
		)))
		if err != nil {
			return err
		}
		if !proceed {
			return fmt.Errorf("configuration annulée : placez-vous dans un dossier de projet (par exemple 'cd mon-projet') puis relancez 'codebox'")
		}
		return nil
	}
	return nil
}

func relWithinDir(base, target string) (string, bool) {
	if rel, err := filepath.Rel(base, target); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, true
	}
	realBase, errBase := filepath.EvalSymlinks(base)
	realTarget, errTarget := filepath.EvalSymlinks(target)
	if errBase != nil || errTarget != nil {
		return "", false
	}
	rel, err := filepath.Rel(realBase, realTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func isSameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if absA, err := filepath.Abs(a); err == nil {
		a = absA
	}
	if absB, err := filepath.Abs(b); err == nil {
		b = absB
	}
	cleanA := filepath.Clean(a)
	cleanB := filepath.Clean(b)
	if cleanA == cleanB {
		return true
	}
	if infoA, errA := os.Stat(cleanA); errA == nil {
		if infoB, errB := os.Stat(cleanB); errB == nil {
			return os.SameFile(infoA, infoB)
		}
	}
	realA, errA := filepath.EvalSymlinks(cleanA)
	realB, errB := filepath.EvalSymlinks(cleanB)
	return errA == nil && errB == nil && filepath.Clean(realA) == filepath.Clean(realB)
}

// firstRunProviderDefaults seeds a project choice from an interrupted journal,
// then from an existing project manifest, and finally from machine settings.
// Credential values are never read here: only their presence is recorded.
func firstRunProviderDefaults(ctx context.Context, opts initOptions, j *codebox.SetupJournal) ([]codebox.SetupPlatform, error) {
	root := opts.Root
	var settings []codebox.ProviderSettings
	if len(j.Platforms) > 0 {
		settings = j.PlatformSettings()
	}
	fromManifest := false
	if len(settings) == 0 {
		if pc, err := codebox.DiscoverProject(root); err == nil {
			if manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(pc.Root)); err == nil && len(manifest.Providers) > 0 {
				settings = append(settings, manifest.Providers...)
				fromManifest = true
			}
		}
	}
	if fromManifest {
		var userProviders []codebox.ProviderSettings
		if us, ok := currentUserSettings(); ok {
			userProviders = append(userProviders, us.Providers...)
		}
		if opts.Set["local-server"] {
			if isClearLocalServerValue(opts.LocalServer) {
				filteredUser := make([]codebox.ProviderSettings, 0, len(userProviders))
				for _, provider := range userProviders {
					if provider.Kind != codebox.ProviderLocal {
						filteredUser = append(filteredUser, provider)
					}
				}
				userProviders = filteredUser
				filteredSettings := make([]codebox.ProviderSettings, 0, len(settings))
				for _, provider := range settings {
					if provider.Kind != codebox.ProviderLocal {
						filteredSettings = append(filteredSettings, provider)
					}
				}
				settings = filteredSettings
			} else {
				local, err := resolveInitLocalServer(ctx, opts.LocalServer)
				if err != nil {
					return nil, err
				}
				if len(userProviders) == 0 {
					userProviders = codebox.DefaultProviderSettings()
				}
				filtered := make([]codebox.ProviderSettings, 0, len(userProviders)+1)
				for _, provider := range userProviders {
					if provider.Kind != codebox.ProviderLocal {
						filtered = append(filtered, provider)
					}
				}
				userProviders = append(filtered, local)
				filteredSettings := make([]codebox.ProviderSettings, 0, len(settings)+1)
				for _, provider := range settings {
					if provider.Kind != codebox.ProviderLocal {
						filteredSettings = append(filteredSettings, provider)
					}
				}
				settings = append(filteredSettings, local)
			}
		}
		if err := codebox.ValidateProjectProviders(settings, userProviders); err != nil {
			return nil, fmt.Errorf("la plateforme du projet ne peut pas être approuvée avant de réutiliser un identifiant : %w", err)
		}
	}
	if len(settings) == 0 {
		if us, ok := currentUserSettings(); ok {
			settings = append(settings, us.Providers...)
		}
	}
	providers, err := codebox.ResolveProviders(settings)
	if err != nil {
		return nil, err
	}
	platforms := make([]codebox.SetupPlatform, 0, len(providers))
	for _, provider := range providers {
		platforms = append(platforms, codebox.SetupPlatform{
			Kind: string(provider.Kind), Name: provider.Name, BaseURL: provider.BaseURL, CredentialRef: provider.CredentialRef,
		})
		if provider.NoKey {
			continue
		}
		if setupCredentialPresentFn(ctx, setupProviderStoreKind(provider)) {
			j.CredentialKinds = addCredentialKind(j.CredentialKinds, string(setupProviderStoreKind(provider)))
		}
	}
	return platforms, nil
}

// firstRunModelDefaults seeds the per-project model picker from an existing
// project manifest first, then from compatible machine-level user settings.
// Returning nil triggers fresh provider defaults (all curated Albert models).
func firstRunModelDefaults(root string, providers []codebox.InferenceProvider) []string {
	filter := func(models []string) []string {
		var out []string
		for _, raw := range models {
			kind, id := codebox.ProviderModelID(raw)
			if id == "" {
				continue
			}
			for _, provider := range providers {
				if provider.Kind == kind {
					out = append(out, raw)
					break
				}
			}
		}
		return out
	}
	if pc, err := codebox.DiscoverProject(root); err == nil {
		if manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(pc.Root)); err == nil && len(manifest.Models) > 0 {
			if compatible := filter(manifest.Models); len(compatible) > 0 {
				return compatible
			}
		}
	}
	if us, ok := currentUserSettings(); ok && len(us.Models) > 0 {
		if compatible := filter(us.Models); len(compatible) > 0 {
			return compatible
		}
	}
	return nil
}

// firstRunDefaultModel resolves the model recorded in the project manifest.
// Existing compatible defaults and saved choices win, and Albert keeps its
// curated default. Otherwise it returns "": the user picks the model.
func firstRunDefaultModel(root string, providers []codebox.InferenceProvider) (string, error) {
	if pc, err := codebox.DiscoverProject(root); err == nil {
		if manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(pc.Root)); err == nil && manifest.Model != "" {
			kind, _ := codebox.ProviderModelID(manifest.Model)
			for _, provider := range providers {
				if provider.Kind == kind {
					return manifest.Model, nil
				}
			}
		}
	}
	if us, ok := currentUserSettings(); ok && us.DefaultModel != "" {
		kind, _ := codebox.ProviderModelID(us.DefaultModel)
		for _, provider := range providers {
			if provider.Kind == kind {
				return us.DefaultModel, nil
			}
		}
	}
	for _, provider := range providers {
		if provider.Kind == codebox.ProviderAlbert {
			if model := defaultSetupModel(); model != "" {
				return model, nil
			}
		}
	}
	for _, provider := range providers {
		if provider.Kind == codebox.ProviderAlbert {
			continue
		}
		if us, ok := currentUserSettings(); ok {
			if ids := codebox.ProviderModelIDs(us.Models, provider.Kind); len(ids) > 0 {
				return codebox.ProviderModelRef(provider.Kind, ids[0]), nil
			}
		}
	}
	// No guess for the other platforms (#760): the user picks the default in
	// the model list. Callers without a picker ask for --model.
	return "", nil
}

// mergeFirstRunMachineProviders updates the selected provider connections while
// preserving unselected machine connections for other projects. A project
// chooses a subset; it never revokes the other saved provider choices.
func mergeFirstRunMachineProviders(selected []codebox.InferenceProvider) []codebox.ProviderSettings {
	return mergeFirstRunMachineProvidersWithOptions(selected, false)
}

func mergeFirstRunMachineProvidersWithOptions(selected []codebox.InferenceProvider, dropLocal bool) []codebox.ProviderSettings {
	var existing []codebox.ProviderSettings
	if path, err := codebox.UserSettingsPath(); err == nil {
		if _, statErr := os.Stat(path); statErr == nil {
			if us, readErr := codebox.ReadUserSettings(codebox.DefaultFS, path); readErr == nil {
				existing = append(existing, us.Providers...)
				if len(existing) == 0 {
					existing = codebox.DefaultProviderSettings()
				}
			}
		}
	}
	merged := make([]codebox.ProviderSettings, 0, len(existing)+len(selected))
	for _, p := range existing {
		if dropLocal && p.Kind == codebox.ProviderLocal {
			continue
		}
		merged = append(merged, p)
	}
	for _, provider := range selected {
		settings := codebox.ProviderSettings{Kind: provider.Kind, Name: provider.Name, BaseURL: provider.BaseURL, CredentialRef: provider.CredentialRef}
		replaced := false
		for i := range merged {
			if merged[i].Kind == provider.Kind {
				merged[i] = settings
				replaced = true
				break
			}
		}
		if !replaced {
			merged = append(merged, settings)
		}
	}
	return merged
}

func firstRunProviderKeyScreenHeader(provider codebox.InferenceProvider, fallback bool) string {
	return providerKeyScreenHeader(provider, fallback)
}
