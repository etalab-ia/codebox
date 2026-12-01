package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

// modelsCmd implements `codebox models` (P10): the validated Albert model
// catalogue. A network failure falls back to the last-known-good cache (a
// stale list beats no list); the model selection is validated against
// whichever list won, and stale selections are called out rather than
// silently kept.
func modelsCmd(args []string) (int, error) {
	if len(args) == 0 {
		// Default view: list the usable models and validate the current
		// selection against the catalogue.
		return modelsListCmd()
	}
	switch args[0] {
	case "list":
		return modelsListCmd()
	default:
		return 2, fmt.Errorf("commande models inconnue : %s (attendu : list)", args[0])
	}
}

func modelsListCmd() (int, error) {
	ctx := context.Background()
	settings, ok := currentUserSettings()
	if !ok {
		settings = codebox.UserSettings{SchemaVersion: 1}
	}
	providerSettings, err := resolveProviderSettingsAt(resolveProjectRootForAux())
	if err != nil {
		return 1, err
	}
	providers, err := codebox.ResolveProviders(providerSettings)
	if err != nil {
		return 1, err
	}
	selection := resolveModelSelection(".")
	for _, provider := range providers {
		if err := modelsListProviderFn(ctx, provider, settings, selection); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

// modelsListProviderFn is the display seam used by project-provider tests;
// production uses the real catalogue path.
var modelsListProviderFn = modelsListProvider

// modelsProviderKeyFn resolves the credential for the selected provider,
// including a provider-level Albert reference. Tests inject a synthetic key.
var modelsProviderKeyFn = resolveProviderKeyForCatalogue

// modelsListProvider lists one platform's usable models and marks the checked
// ones. Albert keeps the last-known-good cache; the other platforms are read
// live because their catalogues are not curated.
func modelsListProvider(ctx context.Context, provider codebox.InferenceProvider, settings codebox.UserSettings, selection string) error {
	var models []codebox.CatalogueModel
	source := "live"
	if provider.Kind == codebox.ProviderAlbert {
		apiKey, err := modelsProviderKeyFn(provider)
		if err != nil {
			return err
		}
		cache := codebox.CatalogueCache{
			FS:  codebox.DefaultFS,
			Dir: codebox.DefaultStateDir(),
			Fetch: func(ctx context.Context) (codebox.Catalogue, error) {
				return catalogueModelFetchFn(ctx, nil, apiKey, codebox.AlbertCatalogueURL())
			},
		}
		catalogue, fresh, loadErr := cache.Load(ctx)
		if loadErr != nil {
			return fmt.Errorf("impossible de charger le catalogue de modèles Albert et aucun cache de dernier état connu n'existe : %w", loadErr)
		}
		models = catalogue.TextGenerationModels()
		if !fresh {
			source = "last-known-good"
			fmt.Fprintln(os.Stderr, "Attention : le catalogue Albert n'a pas pu être récupéré ; affichage de la dernière liste connue.")
		}
		if selection != "" {
			kind, _ := codebox.ProviderModelID(selection)
			if kind == codebox.ProviderAlbert {
				if _, ok := catalogue.Find(selection); !ok && len(models) > 0 {
					fmt.Fprintf(os.Stderr, "Attention : le modèle sélectionné %q ne figure pas dans le catalogue Albert ; il a peut-être été retiré.\n", selection)
				}
			}
		}
	} else if provider.NoKey {
		ids, probeErr := probeLocalModelServerFn(ctx, provider.BaseURL)
		if probeErr != nil {
			fmt.Fprintf(os.Stderr, "Attention : le catalogue %s n'a pas pu être récupéré ; affichage de la sélection actuelle.\n", provider.Name)
			models = providerFallbackModels(settings.Models, provider)
			source = "selection"
		} else {
			for _, id := range ids {
				models = append(models, codebox.CatalogueModel{ID: id, Type: "text-generation"})
			}
		}
	} else {
		apiKey, keyErr := modelsProviderKeyFn(provider)
		if keyErr != nil {
			fmt.Fprintf(os.Stderr, "Attention : %s : %v\n", provider.Name, keyErr)
			models = providerFallbackModels(settings.Models, provider)
			source = "selection"
		} else {
			fetched, fetchErr := codebox.FetchProviderModels(ctx, nil, provider, apiKey)
			if fetchErr != nil {
				fmt.Fprintf(os.Stderr, "Attention : le catalogue %s n'a pas pu être récupéré ; affichage de la sélection actuelle.\n", provider.Name)
				models = providerFallbackModels(settings.Models, provider)
				source = "selection"
			} else {
				models = fetched
			}
		}
	}
	fmt.Printf("modèles %s (%s) :\n", provider.Name, source)
	if len(models) == 0 {
		fmt.Println("  (aucun)")
		return nil
	}
	for _, model := range models {
		marker := "  "
		checked := false
		if provider.Kind == codebox.ProviderAlbert {
			checked = selection == "albert/"+model.ID || matchesAlias(selection, model.Alias)
			for _, id := range codebox.ProviderModelIDs(settings.Models, provider.Kind) {
				if id == model.ID {
					checked = true
				}
			}
		} else {
			checked = containsString(codebox.ProviderModelIDs(settings.Models, provider.Kind), model.ID)
		}
		if checked {
			marker = "->"
		}
		fmt.Printf("%s %-36s contexte : %d\n", marker, model.ID, model.MaxContextLength)
	}
	fmt.Println()
	return nil
}

func providerFallbackModels(refs []string, provider codebox.InferenceProvider) []codebox.CatalogueModel {
	var out []codebox.CatalogueModel
	for _, id := range codebox.ProviderModelIDs(refs, provider.Kind) {
		out = append(out, codebox.CatalogueModel{ID: id})
	}
	return out
}

// resolveProviderKeyForCatalogue obtains a key for a platform's catalogue
// request without exposing it.
func resolveProviderKeyForCatalogue(provider codebox.InferenceProvider) (string, error) {
	return resolveProviderKeyForCatalogueAt(resolveProjectRootForAux(), provider)
}

func resolveProviderKeyForCatalogueAt(projectRoot string, provider codebox.InferenceProvider) (string, error) {
	cfg := codebox.Config{
		CredentialRef: resolveCredentialRef(projectRoot),
		APIKey:        os.Getenv("ALBERT_API_KEY"),
	}
	return codebox.ResolveProviderKey(context.Background(), cfg, provider)
}

// resolveAlbertProviderKeyForCatalogueAt selects Albert from the project's
// effective providers before resolving its credential. This preserves the
// provider-level reference when no legacy top-level reference exists.
func resolveAlbertProviderKeyForCatalogueAt(projectRoot string) (string, error) {
	settings, err := resolveProviderSettingsAt(projectRoot)
	if err != nil {
		return "", err
	}
	providers, err := codebox.ResolveProviders(settings)
	if err != nil {
		return "", err
	}
	for _, provider := range providers {
		if provider.Kind == codebox.ProviderAlbert {
			return resolveProviderKeyForCatalogueAt(projectRoot, provider)
		}
	}
	return "", fmt.Errorf("aucune plateforme Albert configurée pour ce projet")
}

func matchesAlias(selection, alias string) bool {
	if alias == "" {
		return false
	}
	id := strings.TrimPrefix(selection, "albert/")
	for _, a := range strings.Split(alias, ",") {
		if a == id {
			return true
		}
	}
	return false
}

func sourceLabel(fresh bool) string {
	if fresh {
		return "live"
	}
	return "last-known-good"
}

// resolveAlbertKeyForCatalogue obtains a key for the catalogue request via
// the normal resolution chain (credentialRef > legacy env > store), without
// exposing it.
func resolveAlbertKeyForCatalogue() (string, error) {
	return resolveAlbertKeyForCatalogueAt(resolveProjectRootForAux())
}

// resolveAlbertKeyForCatalogueAt resolves the key for a specific project root,
// so a command configuring one directory does not read another's
// credentialRef (the reference lives in the project manifest).
func resolveAlbertKeyForCatalogueAt(projectRoot string) (string, error) {
	return resolveAlbertKeyForCredentialRef(resolveCredentialRef(projectRoot))
}

func resolveAlbertKeyForDefaultCatalogue() (string, error) {
	return resolveAlbertKeyForCredentialRef("")
}

func resolveAlbertKeyForCredentialRef(credentialRef string) (string, error) {
	cfg := codebox.Config{CredentialRef: credentialRef, APIKey: os.Getenv("ALBERT_API_KEY")}
	v, _, _, _, err := codebox.ResolveAlbert(ctxForCatalogue(), cfg, "")
	if err != nil {
		return "", fmt.Errorf("un identifiant Albert est nécessaire pour récupérer le catalogue de modèles : %w", err)
	}
	return v, nil
}

func ctxForCatalogue() context.Context { return context.Background() }

// resolveProjectRootForAux discovers the project root for commands that run
// before the main flow's discovery. Best-effort: "." when discovery fails.
func resolveProjectRootForAux() string {
	if pc, err := codebox.DiscoverProject("."); err == nil {
		return pc.Root
	}
	return "."
}
