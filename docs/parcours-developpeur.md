# Parcours du développeur

Cette page suit un projet de bout en bout : installer codebox, faire le premier démarrage, travailler avec l'agent dans la sandbox, récupérer ses changements et ouvrir une pull request. Elle décrit le fonctionnement par défaut : sandbox Microsandbox et agent OpenCode.

## 1. Installer

Dans le dossier de votre projet, sur macOS ou Linux :

```sh
cd mon-projet
curl -fsSL https://raw.githubusercontent.com/etalab-ia/codebox/main/scripts/install.sh | sh
```

Sous Windows, utilisez la commande PowerShell du [README](../README.md). L'installateur vérifie le fichier téléchargé et propose d'ajouter `codebox` au `PATH`. Si ce poste n'est pas encore configuré, il lance ensuite le premier démarrage. Préparez une clé d'API (Albert API, Mistral AI ou une plateforme compatible OpenAI) ou un serveur de modèles local. Détails : [installation](installation.md).

## 2. Premier démarrage : trois choix

Le premier `codebox` dans un projet affiche un écran d'accueil, puis trois étapes :

1. **[1/3] Provider et clé** : Albert API (recommandé), Mistral AI, une plateforme compatible OpenAI ou un serveur local. La clé est rangée dans le trousseau du poste, jamais dans le projet.
2. **[2/3] Modèles** : les modèles que l'agent pourra utiliser, et celui qu'il utilise par défaut.
3. **[3/3] Skills** : des référentiels à donner à l'agent. Aucun n'est coché par défaut.

Si le poste ne peut pas faire tourner la sandbox, codebox s'arrête et liste les points à corriger. La sandbox est téléchargée au premier lancement, après ces questions.

## 3. Travailler dans la sandbox

```sh
codebox
```

codebox démarre la sandbox et ouvre l'agent dans votre terminal. Pour utiliser Pi à la place d'OpenCode : `codebox --harness pi`.

**Ce que l'agent voit.** L'agent travaille sur une copie filtrée de votre projet, jamais sur votre dossier. Certains fichiers ne sont pas copiés :

- les fichiers `.env`, sauf `.env.example` et `.env.sample` ;
- les fichiers ignorés par Git ;
- les fichiers signalés par le détecteur de secrets ;
- les liens symboliques ;
- le dossier `.git` : la sandbox a son propre dépôt Git.

Trois commandes servent à gérer cette copie :

- `codebox workspace status` montre ce qui est copié, ce qui est refusé, et pourquoi ;
- `codebox workspace allow <chemin>` ajoute un fichier précis ;
- `codebox workspace sync` met la copie à jour si vous avez modifié votre dossier entre-temps.

**Le réseau.** Par défaut (mode `strict`), la sandbox ne joint que la plateforme de modèles choisie et les services que vous avez approuvés. L'agent n'a pas accès au web. Pour une session seulement :

- `codebox --network registries` ajoute les principaux registres de paquets (npm, PyPI, Go…) pour installer des dépendances ;
- `codebox --network open` ouvre Internet public, mais pas votre réseau local.

Ce choix n'est pas enregistré : le lancement suivant revient en `strict`.

**Le navigateur de test.** `codebox --browser` donne à l'agent un navigateur Chromium dans la sandbox, pour tester une application qu'il y a lancée. Il ne fonctionne qu'avec OpenCode sur Microsandbox et vaut pour ce lancement seulement. Voir [MCP navigateur](config.md#mcp-navigateur).

Le mode réseau, le navigateur et l'agent sont fixés à la création de la sandbox. Pour en changer sur une sandbox existante, codebox vous demande de la recréer avec `codebox recreate`, ce qui efface son contenu. Récupérez d'abord vos changements (étape 5).

## 4. Quitter l'agent

Quand vous quittez l'agent, codebox affiche « Session terminée. ». Si la sandbox tourne encore, il fait le point :

- **Branche de l'agent** : si l'agent a créé une branche dans la sandbox, codebox l'indique. Il précise si elle a été poussée et donne le lien de la pull request, par exemple « Branche pushée : <branche>, pull request en draft : <lien> » ou « Branche créée dans la sandbox mais non pushée : <branche> ». Ce n'est possible qu'avec l'accord GitHub (étape 6).
- **Avertissement sur les fichiers sensibles** : si l'agent a modifié des fichiers sensibles, codebox les liste d'abord :
  - la CI (`.github/`, `.gitlab-ci.yml`) ;
  - les instructions d'agent (`AGENTS.md`, `CLAUDE.md`) ;
  - la configuration de l'outillage (`.codebox/`, `.opencode/`, `.pi/`, `Makefile`, `Dockerfile`, `package.json`, `go.mod`…) ;
  - les tests.

  Cet avertissement ne bloque rien : relisez ces fichiers avant de les récupérer.
- **Fichiers non récupérés** : codebox indique combien de fichiers l'agent a modifiés sans qu'ils soient dans votre dossier ni déjà poussés sur sa branche. Il propose « Les récupérer maintenant (codebox workspace apply) » ou « Plus tard ». Sans terminal interactif, il affiche seulement la commande à lancer.
- **Arrêter la sandbox ?** « Non » (recommandé) : la reprise est immédiate, mais la mémoire reste réservée. « Oui » : la mémoire est libérée, et la reprise prend plus de temps. Si vous avez choisi « Plus tard », gardez la sandbox démarrée jusqu'à la récupération.

Pour reprendre la session : `codebox`.

**Identité de l'agent.** Dans la sandbox, l'agent commite sous sa propre identité, jamais la vôtre : `codebox (AI agent) <codebox@noreply.etalab.gouv.fr>`. Chaque commit fait dans la sandbox se termine par deux lignes, appelées « trailers », qui nomment l'outil, l'agent et le modèle, par exemple :

```text
Assisted-by: codebox <version> (OpenCode)
Co-Authored-By: albert/deepseek-v4-flash (albert)
```

Sans accord GitHub, ces commits restent dans la sandbox. L'étape 5 ramène des fichiers dans votre dossier, pas ces commits. Avec l'accord GitHub, une branche poussée par l'agent garde cette identité et ces trailers.

Avec agent-vm (`--runtime agent-vm`), le dossier du projet est partagé avec la sandbox. Les changements de l'agent y sont donc déjà, et la sortie ne propose pas de récupération.

## 5. Récupérer les changements : `codebox workspace apply`

```sh
codebox workspace apply
```

1. **Relecture** : codebox liste les fichiers modifiés par l'agent, avec les lignes ajoutées et retirées. Les changements que l'agent a déjà commités dans la sandbox sont inclus.
2. **Choix** : « Appliquer tout à votre dossier », « Voir le détail (fichier par fichier, avec choix) » ou « Ne rien appliquer ».

Un fichier refusé par le filtre de copie n'est pas appliqué. Un fichier que vous avez aussi modifié dans votre dossier n'est jamais écrasé : codebox garde son patch et indique où le trouver.

`codebox workspace apply --all` applique tout sans poser de question, comme lorsqu'il n'y a pas de terminal interactif. Pour obtenir un patch à relire plutôt qu'une application directe : `codebox workspace export`, puis `git apply`. Détails : [sécurité du workspace](workspace-security.md).

## 6. Commiter et ouvrir la pull request

**Par défaut, sans accord GitHub**, rien ne sort de la sandbox vers votre forge. Après `apply`, les changements sont dans votre dossier mais pas encore commités. codebox ne commite rien et ne pousse rien depuis votre poste. La suite se fait avec votre propre Git et vos outils habituels :

```sh
git diff
git switch -c ma-branche
git add <fichiers>
git commit
git push -u origin ma-branche
gh pr create   # ou glab mr create, ou l'interface web de votre forge
```

Le commit porte votre identité Git et votre signature. Les trailers de l'étape 4 ne sont pas recopiés : si votre projet demande de signaler l'usage de l'IA, ajoutez-les vous-même, par exemple avec `git commit --trailer "Assisted-by: codebox <version> (OpenCode)"`.

**Avec l'accord GitHub** (Microsandbox uniquement), l'agent peut pousser une branche et ouvrir une pull request en draft depuis la sandbox. Aucun push n'est automatique. Les commits poussés portent l'identité de l'agent et les trailers de l'étape 4. L'écran de sortie affiche la branche et le lien de la pull request. Relisez-la sur GitHub comme toute contribution. Pour activer cet accord :

```sh
codebox auth add github
codebox init --github
```

L'accord reste enregistré sur votre poste, jamais dans le projet. Détails : [GitHub dans la sandbox](credentials.md#github-dans-la-sandbox).

## 7. Où vit la configuration de chaque agent

Après le premier démarrage, chaque agent garde sa propre configuration :

- **OpenCode** : `opencode.json` (ou `opencode.jsonc`) à la racine du projet, et `~/.config/opencode/` dans la sandbox. Changez de modèle avec `/models`. codebox gère le modèle et la liste des modèles autorisés. Si votre fichier indique un autre `model`, codebox affiche la différence et c'est sa valeur qui s'applique.
- **Pi** : `.pi/settings.json` dans le projet, qui l'emporte sur `~/.pi/agent/` dans la sandbox. Changez de modèle avec `/model`.

Les réglages codebox du projet sont dans `.codebox/project.json` et se changent avec `codebox init`. Les clés d'API se gèrent avec `codebox auth`. Si l'agent modifie `.opencode/`, `.pi/` ou `.codebox/`, l'avertissement de l'étape 4 le signale. Détails : [configuration](config.md).
