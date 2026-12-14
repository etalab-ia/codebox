# codebox

[![CI](https://github.com/etalab-ia/codebox/actions/workflows/ci.yml/badge.svg)](https://github.com/etalab-ia/codebox/actions/workflows/ci.yml)
[![version](https://img.shields.io/github/v/release/etalab-ia/codebox?label=version&sort=semver)](https://github.com/etalab-ia/codebox/releases/latest)
[![licence](https://img.shields.io/github/license/etalab-ia/codebox?label=licence)](LICENSE)
![statut](https://img.shields.io/badge/statut-b%C3%AAta-yellow)

> **Version bêta** : codebox s'utilise au quotidien, mais ses commandes et ses réglages peuvent encore changer.

codebox fait travailler un agent de code IA dans une machine virtuelle isolée, sur votre poste. L'agent ne voit qu'une copie filtrée de votre projet, sans vos secrets, et rien ne change dans votre dossier sans votre accord. codebox s'adresse aux agents publics qui découvrent le code avec l'IA comme à ceux qui utilisent déjà Claude Code et veulent un cadre plus sûr. Il fonctionne avec les modèles souverains d'[Albert API](https://albert.api.etalab.gouv.fr) et deux agents au choix : OpenCode et Pi.

## Installer

Sur macOS ou Linux, dans le dossier de votre projet :

```sh
cd mon-projet
curl -fsSL https://raw.githubusercontent.com/etalab-ia/codebox/main/scripts/install.sh | sh
```

Sous Windows, dans PowerShell :

```powershell
cd mon-projet
irm https://raw.githubusercontent.com/etalab-ia/codebox/main/scripts/install.ps1 | iex
```

L'installateur vérifie le fichier téléchargé, propose d'ajouter `codebox` au `PATH`, puis lance le premier démarrage si ce poste n'est pas encore configuré. Il vous faut une clé d'API (Albert API, Mistral AI ou une plateforme compatible OpenAI) ou un serveur de modèles local. La sandbox est téléchargée et vérifiée automatiquement : rien d'autre à installer ; en isolation partielle (`--isolation backend`), le poste doit fournir l'OpenCode CLI (`npm install -g @opencode/cli@2.4.1`). Détails : [docs/installation.md](docs/installation.md).

## Premier démarrage

codebox vous pose trois questions, une seule fois :

1. **[1/3] Provider et clé** : Albert API (recommandé), Mistral AI, une plateforme compatible OpenAI ou un serveur local (Ollama, LM Studio, llama.cpp, sans clé). La clé reste dans le trousseau du poste, jamais dans le projet.
2. **[2/3] Modèles** : les modèles que l'agent pourra utiliser, et celui qu'il utilise par défaut.
3. **[3/3] Skills** : des référentiels de l'État à donner à l'agent (sécurité ANSSI, RGAA, DSFR…). Aucun n'est coché par défaut.

## Au quotidien

```sh
cd mon-projet
codebox
```

codebox démarre la sandbox et ouvre l'agent dans votre terminal. L'agent travaille sur une copie du projet : les fichiers `.env`, les fichiers ignorés par Git et les secrets restent sur votre poste.

Quand vous quittez l'agent, codebox liste les fichiers qu'il a modifiés, avec leurs lignes ajoutées et retirées, et propose de les récupérer dans votre dossier avec `codebox workspace apply`. Vous relisez les changements avant de les appliquer. Si vous répondez « Plus tard », lancez `codebox workspace apply` quand vous le souhaitez.

## Options de lancement

| Option | Effet |
|---|---|
| `--harness opencode` ou `--harness pi` | Choisit l'agent : OpenCode (par défaut) ou Pi, plus léger. |
| `--runtime microsandbox` ou `--runtime agent-vm` | Choisit la sandbox : Microsandbox (par défaut) ou agent-vm (macOS et Linux). agent-vm partage directement le dossier du projet et la clé avec la sandbox ; il faut alors ajouter `--acknowledge-guest-credentials`. |
| `--browser` | Ajoute le MCP chrome-devtools : l'agent ouvre l'application sur `localhost`, lit les erreurs de la console et les requêtes réseau, prend des captures d'écran. Utile pour le front-end ; environ 2,6 Go à télécharger au premier lancement ; OpenCode ou Pi sur Microsandbox uniquement. La revue visuelle demande un modèle qui lit les images (changer avec `/models`) ; sinon l'agent travaille avec la console et le réseau seulement : le modèle par défaut, DeepSeek V4 Flash, ne lit pas ses captures (« attachement en image impossible pour ce modèle »). |
| `--no-browser` | Retire le navigateur de test mémorisé et revient à la valeur par défaut. |

Ces options sont mémorisées pour le projet (dans `.codebox/project.json`) : un simple `codebox` les réutilise. `--harness opencode`, `--runtime microsandbox` et `--no-browser` reviennent aux valeurs par défaut.

Exemple : `codebox --harness pi`. Toutes les commandes : `codebox help`.

## Configuration de chaque agent

Après le premier démarrage, chaque agent garde sa propre configuration :

- **OpenCode** : `opencode.json` (ou `opencode.jsonc`) à la racine du projet, et `~/.config/opencode/` dans la sandbox. Changez de modèle avec `/models`.
- **Pi** : `.pi/settings.json` dans le projet, et `~/.pi/agent/` dans la sandbox. Changez de modèle avec `/model`.

Les clés d'API se gèrent avec `codebox auth`, les réglages du projet avec `codebox init`. Détails : [docs/config.md](docs/config.md).

## Plateformes

macOS (Apple Silicon) et Linux (avec KVM) sont pris en charge. Windows est en « best effort » : il peut fonctionner, mais sans garantie. Détails : [docs/plateformes.md](docs/plateformes.md).

## Documentation

- [Démarrage rapide](docs/quickstart.md) et [Utilisation](docs/usage.md) : commandes, instances par projet, niveaux d'isolation.
- [Parcours du développeur](docs/parcours-developpeur.md) : de l'installation à la pull request, étape par étape.
- [Sécurité du workspace](docs/workspace-security.md) : copie filtrée, récupération des changements avec `codebox workspace apply`, ou `codebox workspace export` pour obtenir un patch à relire.
- [Identifiants et secrets](docs/credentials.md), [VS Code et ACP](docs/vscode.md), [Runtime Microsandbox](docs/runtime-microsandbox.md), [Runtime agent-vm](docs/runtime-agent-vm.md), [Dépannage](docs/troubleshooting.md).
- Contribuer : [CONTRIBUTING.md](CONTRIBUTING.md), [AGENTS.md](AGENTS.md), [docs/development.md](docs/development.md), [docs/design.md](docs/design.md).

codebox · département IA dans l'État (IAE), DINUM · Licence MIT
