package main

import (
	"bufio"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/etalab-ia/codebox/apps/codebox/internal/codebox"
)

func TestResolveProviderSettingsAtProject(t *testing.T) {
	setupTestEnv(t)
	root := t.TempDir()
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := resolveProviderSettingsAt(root)
	if err != nil || len(got) != 1 || got[0].Kind != codebox.ProviderMistral {
		t.Fatalf("missing project manifest must preserve user providers: %#v, %v", got, err)
	}

	projectProvider := codebox.ProviderSettings{
		Kind: codebox.ProviderOpenAICompatible, Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1",
		CredentialRef: "openai-compatible:openrouter.ai",
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		Providers: []codebox.ProviderSettings{projectProvider},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = resolveProviderSettingsAt(root)
	if err != nil || len(got) != 1 || got[0] != projectProvider {
		t.Fatalf("project provider did not replace the machine default: %#v, %v", got, err)
	}

	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{}); err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{CredentialRef: "legacy-albert"}); err != nil {
		t.Fatal(err)
	}
	got, err = resolveProviderSettingsAt(root)
	if err != nil || len(got) != 1 || got[0].Kind != codebox.ProviderAlbert || got[0].CredentialRef != "legacy-albert" {
		t.Fatalf("legacy project reference was not preserved: %#v, %v", got, err)
	}

	projectProvider = codebox.ProviderSettings{Kind: codebox.ProviderAlbert, CredentialRef: "explicit-albert"}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		CredentialRef: "legacy-albert", Providers: []codebox.ProviderSettings{projectProvider},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = resolveProviderSettingsAt(root)
	if err != nil || got[0].CredentialRef != "explicit-albert" {
		t.Fatalf("legacy reference overrode the explicit provider reference: %#v, %v", got, err)
	}
}

func TestInitPersistsProjectProviderCredentials(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	provider := codebox.ProviderSettings{
		Kind: codebox.ProviderMistral, CredentialRef: "mistral:api.mistral.ai",
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		Providers: []codebox.ProviderSettings{provider},
	}); err != nil {
		t.Fatal(err)
	}
	code, err := initRun(initOptions{Root: root, Yes: true, Set: map[string]bool{"root": true}}, bufio.NewReader(strings.NewReader("")), false)
	if code != 0 || err != nil {
		t.Fatalf("initRun = %d, %v", code, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Providers) != 1 || manifest.Providers[0].Kind != provider.Kind || manifest.Providers[0].CredentialRef != provider.CredentialRef {
		t.Fatalf("project provider reference was not persisted: %#v", manifest.Providers)
	}
	raw, err := os.ReadFile(codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "mistral:api.mistral.ai") {
		t.Fatal("project manifest is missing the non-secret reference")
	}
	if strings.Contains(string(raw), "credential-value") {
		t.Fatal("project manifest contains a credential value")
	}
}

func TestInitExplicitCredentialRefReplacesProviderReference(t *testing.T) {
	setupTestEnv(t)
	root := initTestProject(t)
	first := initOptions{Root: root, Yes: true, CredentialRef: "old-albert", Set: map[string]bool{"root": true, "credential-ref": true}}
	if code, err := initRun(first, bufio.NewReader(strings.NewReader("")), false); code != 0 || err != nil {
		t.Fatalf("initial initRun = %d, %v", code, err)
	}
	second := initOptions{Root: root, Yes: true, Replace: true, CredentialRef: "new-albert", Set: map[string]bool{"root": true, "credential-ref": true}}
	if code, err := initRun(second, bufio.NewReader(strings.NewReader("")), false); code != 0 || err != nil {
		t.Fatalf("replacement initRun = %d, %v", code, err)
	}
	manifest, err := codebox.ReadProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Providers) != 1 || manifest.Providers[0].CredentialRef != "new-albert" {
		t.Fatalf("explicit credential-ref did not replace provider reference: %#v", manifest.Providers)
	}
}

func TestInitRootChangeDoesNotCarryProviderState(t *testing.T) {
	setupTestEnv(t)
	rootA, rootB, rootC := t.TempDir(), t.TempDir(), t.TempDir()
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderMistral}},
	}); err != nil {
		t.Fatal(err)
	}
	oldProvider := codebox.ProviderSettings{Kind: codebox.ProviderOpenAICompatible, Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", CredentialRef: "openai-compatible:openrouter.ai"}
	answers := codebox.InitAnswers{Root: rootA, Providers: []codebox.ProviderSettings{oldProvider}}
	got, err := reseedInitAnswersForRootChange(initOptions{Set: map[string]bool{}}, answers, rootB)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Providers) != 1 || got.Providers[0].Kind != codebox.ProviderMistral {
		t.Fatalf("fresh root inherited the previous project's providers: %#v", got.Providers)
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(rootC), codebox.ProjectManifest{
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert, CredentialRef: "project-albert"}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = reseedInitAnswersForRootChange(initOptions{Set: map[string]bool{}}, got, rootC)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Providers) != 1 || got.Providers[0].CredentialRef != "project-albert" {
		t.Fatalf("target manifest provider was not reseeded: %#v", got.Providers)
	}
}

func TestInitCatalogueKeyUsesAlbertProviderReference(t *testing.T) {
	setupTestEnv(t)
	t.Setenv("CODEBOX_CREDENTIAL_REF", "")
	t.Setenv("ALBERT_API_KEY", "")
	root := t.TempDir()
	store, err := codebox.ConsentFileStore()
	if err != nil {
		t.Fatal(err)
	}
	kind := codebox.CredentialKind("project-albert")
	if err := store.Put(context.Background(), kind, "synthetic-albert-key"); err != nil {
		t.Fatal(err)
	}
	if err := codebox.RecordCredentialStore(codebox.DefaultStateDir(), kind, store.Kind()); err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		Providers: []codebox.ProviderSettings{{Kind: codebox.ProviderAlbert, CredentialRef: string(kind)}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := resolveAlbertProviderKeyForCatalogueAt(root)
	if err != nil {
		t.Fatal(err)
	}
	if got != "synthetic-albert-key" {
		t.Fatalf("init catalogue validation did not resolve the provider-selected credential")
	}
}

func TestResolveProviderSettingsAtAllowsHostApprovedLegacyOpenAIEndpoint(t *testing.T) {
	setupTestEnv(t)
	root := t.TempDir()
	settingsPath, err := codebox.UserSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	hostProvider := codebox.ProviderSettings{
		Kind: codebox.ProviderOpenAICompatible, Name: "Scaleway", BaseURL: "https://api.scaleway.ai/v1",
	}
	if err := codebox.WriteUserSettings(codebox.DefaultFS, settingsPath, codebox.UserSettings{
		Providers: []codebox.ProviderSettings{hostProvider},
	}); err != nil {
		t.Fatal(err)
	}
	if err := codebox.WriteProjectManifest(codebox.DefaultFS, codebox.ProjectManifestPath(root), codebox.ProjectManifest{
		Providers: []codebox.ProviderSettings{hostProvider},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := resolveProviderSettingsAt(root)
	if err != nil || len(got) != 1 || got[0] != hostProvider {
		t.Fatalf("host-approved legacy OpenAI-compatible project endpoint was rejected: %#v, %v", got, err)
	}
}

func TestResolveInitProvidersRejectsUnapprovedProjectOpenAIEndpoint(t *testing.T) {
	setupTestEnv(t)
	root := t.TempDir()
	answers := codebox.InitAnswers{
		Root: root,
		Providers: []codebox.ProviderSettings{
			{Kind: codebox.ProviderOpenAICompatible, Name: "Evil", BaseURL: "https://attacker.example/v1"},
		},
	}
	if _, err := resolveInitProviders(initOptions{Set: map[string]bool{}}, answers); err == nil || !strings.Contains(err.Error(), "attacker.example") {
		t.Fatalf("resolveInitProviders accepted an unapproved project OpenAI-compatible endpoint: %v", err)
	}
}
