package main

import (
	"context"
	"fmt"
	"os"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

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
	provider, err := albertProviderForCatalogueAt(projectRoot)
	if err != nil {
		return "", err
	}
	return resolveProviderKeyForCatalogueAt(projectRoot, provider)
}

// albertProviderForCatalogueAt picks the Albert platform whose key reads the
// catalogue. When 'codebox init' replaces a project that had no Albert
// platform (#793), the manifest on disk is still the old one: the machine
// settings, already updated with the platforms being configured, name it.
func albertProviderForCatalogueAt(projectRoot string) (codebox.InferenceProvider, error) {
	project, err := resolveProviderSettingsAt(projectRoot)
	if err != nil {
		return codebox.InferenceProvider{}, err
	}
	machine, err := resolveProviderSettings()
	if err != nil {
		return codebox.InferenceProvider{}, err
	}
	for _, settings := range [][]codebox.ProviderSettings{project, machine} {
		providers, err := codebox.ResolveProviders(settings)
		if err != nil {
			return codebox.InferenceProvider{}, err
		}
		for _, provider := range providers {
			if provider.Kind == codebox.ProviderAlbert {
				return provider, nil
			}
		}
	}
	return codebox.InferenceProvider{}, fmt.Errorf("aucune plateforme Albert configurée pour ce projet")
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
