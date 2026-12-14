# Utilisation

## Commandes

```bash
codebox                            # démarre (RUNTIME) et attache le TUI
codebox --microsandbox             # démarre Microsandbox et attache le TUI
codebox --agent-vm                 # démarre agent-vm et attache le TUI
codebox --runtime agent-vm         # équivaut à --agent-vm (microsandbox ou agent-vm)
codebox --harness pi               # lance l'agent Pi (opencode par défaut)
codebox --browser                  # ajoute le MCP navigateur chrome-devtools (OpenCode ou Pi, Microsandbox)
codebox --no-browser               # retire le navigateur de test mémorisé
codebox start --microsandbox       # démarre un backend sans attacher le TUI
codebox stop                       # arrête l'instance du projet courant
codebox stop --all                 # arrête toutes les instances codebox
codebox check                      # santé du backend actif + provider Albert + ports forwardés (Microsandbox)
codebox logs --microsandbox        # affiche les journaux puis quitte
codebox logs --follow --microsandbox # suit les journaux jusqu'à interruption
codebox shell --microsandbox       # shell dans un runtime explicite
codebox restart --microsandbox     # arrête puis relance l'instance existante
codebox recreate --microsandbox    # recrée le sandbox (destructif, demande confirmation)
codebox clean --microsandbox       # supprime le sandbox et son état local (approbations comprises)
codebox doctor --microsandbox      # vérifie l'installation du runtime
codebox version                    # identifie le binaire (version, commit, plateforme)
codebox help                       # liste les commandes
```

Ces options sont mémorisées pour le projet (dans `.codebox/project.json`) : un simple `codebox` les réutilise. `--harness opencode`, `--runtime microsandbox` et `--no-browser` reviennent aux valeurs par défaut.

Lancer `codebox` sans commande utilise Microsandbox/full par défaut et lance le TUI OpenCode dans la sandbox. S'il existe déjà une session dans le projet, le TUI la reprend automatiquement (`opencode --continue`) ; au premier lancement, il s'ouvre normalement. `/new` démarre une nouvelle conversation. Si codebox ne peut pas vérifier l'existence de la session ou si le CLI OpenCode installé n'annonce pas `--continue`, il avertit et ouvre le TUI sans reprise plutôt que d'échouer. En mode backend explicite, le serveur de la sandbox écoute sur 4096 et le TUI du poste s'y attache ; ce port n'est pas transféré en mode full. Les previews Microsandbox sont publiées sur `127.0.0.1` pour les ports déclarés dans le champ `ports` de `.codebox/project.json` (aucun port n'est publié par défaut afin de laisser plusieurs projets tourner en parallèle ; un changement s'applique à la recréation de la sandbox ; voir [Configuration](config.md)). Les commandes et les flags de runtime peuvent être donnés dans n'importe quel ordre (`codebox --microsandbox start` et `codebox start --microsandbox` sont équivalents). La commande `code` n'existe pas : la taper renvoie une erreur explicite.

`codebox --browser` ajoute le MCP chrome-devtools : l'agent ouvre l'application sur `localhost`, lit les erreurs de la console et les requêtes réseau, et prend des captures d'écran. C'est utile pour le travail front-end. Le premier lancement télécharge environ 2,6 Go ; l'option fonctionne avec OpenCode et Pi sur Microsandbox uniquement. La revue visuelle demande un modèle qui lit les images (changer avec `/models`) ; sinon l'agent travaille avec la console et le réseau seulement : le modèle par défaut, DeepSeek V4 Flash, ne lit pas ses captures (« attachement en image impossible pour ce modèle »). Voir [MCP navigateur](config.md#mcp-navigateur).

Les environnements sont identifiés par projet (répertoire racine du worktree Git) : chaque projet a sa propre instance `cb-<nom>-<suffixe>`, et les commandes `stop`, `logs`, `shell`, `clean` et `check` ciblent le projet courant. `codebox stop` n'arrête que l'instance du projet courant ; `codebox stop --all` arrête toutes les instances codebox, tous runtimes confondus. Les instances legacy (singleton d'avant l'identification par projet) restent découvrables pour les opérations explicites et ne sont jamais renommées ni supprimées automatiquement.

Les runtimes ne doivent pas tourner simultanément si leurs ports de preview entrent en conflit. Le port serveur 4096 n'est transféré qu'en mode backend. Si un autre runtime est déjà actif, `codebox` (attachement), `codebox start` et `codebox restart` proposent de l'arrêter avant de continuer. Quand tu quittes le TUI OpenCode, l'attachement propose aussi d'arrêter le backend ; répondre non le laisse disponible pour une reconnexion. `codebox restart` arrête puis relance la même instance sans la recréer ; `codebox recreate` détruit et reconstruit l'environnement, perdant les sessions, les outils installés et les fichiers propres à la sandbox. La recréation sauvegarde d'abord le travail de la sandbox, propose de l'appliquer dans ton dossier, puis demande une confirmation interactive, comme au lancement après un changement de configuration (refusée hors TTY, pour CI et scripts). `codebox clean --microsandbox` supprime la sandbox puis tout le dossier d'état local de l'instance (`~/.local/state/codebox/instances/<instance>/`), approbations de liaison comprises ; si la suppression de la sandbox échoue, l'état est conservé. Les patchs du travail de l'agent pas encore appliqué (`recreate-backup-*.patch`, `unapplied-guest-changes.patch`, `guest-changes.patch`) sont listés avant la suppression : dans un terminal, `codebox clean` demande s'il faut les supprimer aussi (non par défaut) ; hors terminal, ils sont conservés et leur chemin est affiché. `codebox recreate` conserve l'état local.

## Premier lancement Microsandbox

Dans un terminal interactif, le lancement affiche les étapes terminées : copie du projet, skills, MCP et disponibilité de l'agent. La copie indique les fichiers `.env` et les fichiers sensibles exclus. Les avertissements sont regroupés sur une seule ligne.

Si le projet contient des plugins ou des commandes MCP non approuvés, un menu propose **Approuver et démarrer**, **Voir le détail** ou **Quitter**. L'approbation reste sur le poste et porte sur le contenu présenté. Un fichier modifié exige une nouvelle approbation. Cela inclut le contenu des plugins locaux déclarés, y compris avec une URL `file://` : leurs chemins doivent rester dans le projet et ne pas utiliser de liens symboliques. Sans terminal interactif, le lancement reste bloqué : relire les entrées avec `codebox trust status`, puis les approuver explicitement avec `codebox trust approve`.

La durée complète d'un démarrage réussi, y compris la mise à jour de la configuration de l'instance, est enregistrée dans le répertoire d'état local (`launch-timings.json`). En mode backend, la mesure inclut l'attente de disponibilité de l'agent ; une attente qui échoue n'enregistre aucune durée. Le premier démarrage avec installation des outils et les démarrages suivants ont des mesures séparées. Sans mesure préalable, aucune durée chiffrée n'est annoncée. La première durée avec installation reste conservée, même après de nouveaux démarrages.

La version gérée est **OpenCode v2.4.1**, distribuée par `@opencode/cli` (et non par l'ancien paquet `opencode-ai`). En mode `full`, les sondes de session et le TUI utilisent `--standalone` : aucun service OpenCode autonome ne doit survivre au propriétaire du terminal. En mode `backend`, `opencode --server <url>` remplace `opencode attach`, avec un mot de passe transmis uniquement dans l'environnement (`OPENCODE_PASSWORD`) et l'identité fixe `opencode`. La santé utilise `/api/info` et les sessions l'API v2 paginée, limitée au projet de la sandbox.

**Migration depuis v1.** Sur le poste, désinstaller `opencode-ai` avant d'installer `@opencode/cli@2.4.1` évite la collision npm sur le binaire `opencode`. Les VM agent-vm gérées sont mises à jour en place au lancement, sans supprimer leurs sessions ; un template agent-vm personnalisé doit fournir v2.4.1 lui-même. Les anciens sandboxes Microsandbox ont un script d'entrée immuable : codebox refuse de les réutiliser et demande `codebox recreate --microsandbox`. Exporter d'abord les sessions et les changements utiles : cette recréation est destructive et n'est jamais automatique. La reprise automatique concerne les sessions du magasin v2 ; codebox n'effectue pas de conversion des anciennes bases v1. Conserver des exports réalisés avec l'ancien CLI si leur historique doit être importé dans v2 (`opencode session import <fichier>`). `codebox shell` et `codebox stop` restent utilisables sur un ancien sandbox pour récupérer les données avant toute recréation. Les projets peuvent conserver leur JSONC v1 : OpenCode traduit les champs historiques ; codebox émet des providers et permissions natifs v2 et contrôle aussi les déclarations `plugins` et `mcp.servers` dans sa revue de confiance.

OpenCode conserve la version installée dans la sandbox : la vérification de mise à jour est désactivée au lancement, quel que soit le runtime (Microsandbox, agent-vm), par la variable d'environnement `OPENCODE_DISABLE_AUTOUPDATE=1`. Le service de mise à jour v2 lit cette variable de processus ; codebox ne s'appuie pas sur un champ de configuration historique `autoupdate` et ne réécrit pas les fichiers globaux de l'utilisateur. `opencode upgrade` reste disponible pour une mise à jour volontaire.

## Niveaux d'isolation

`--isolation backend|full` (ou la variable d'environnement `ISOLATION`) choisit où vit l'agent :

```bash
codebox --microsandbox --isolation full    # tout l'agent tourne dans la microVM
codebox --agent-vm --isolation backend     # serveur dans la VM, TUI sur le poste
```

En mode `full` (défaut sur un poste/projet non configuré), le TUI lui-même tourne dans la sandbox et le poste n'est qu'un passe-plat terminal ; `codebox check` rapporte alors l'état de la VM au lieu de sonder un endpoint de santé, qui n'existe pas dans ce mode. Le mode `backend` est un choix explicite : `opencode serve` tourne dans la sandbox et le TUI s'y attache depuis le poste ; seul le processus serveur est confiné, le TUI et les identifiants de connexion restent côté poste. Sur le runtime Microsandbox, `check` sonde aussi chaque port explicitement configuré par le projet depuis le poste : toute réponse HTTP est une preview joignable, aucune réponse suggère le correctif côté sandbox (bind `0.0.0.0`). Les autres runtimes n'ont pas de forward de port du poste et ne sont pas sondés.

```bash
codebox check --isolation full             # état de la VM, pas de health check
```

## Traçabilité des commits

Chaque commit effectué dans la sandbox reçoit automatiquement deux en-têtes de fin (`trailers`) via le hook `prepare-commit-msg` installé par codebox :

- `Assisted-by: codebox <version> (<harness>)`, avec la version du binaire codebox et le harness utilisé (OpenCode ou Pi) ;
- `Co-Authored-By: <modèle> (<fournisseur>)`, avec la sélection de modèle de lancement du projet au format fournisseur/modèle.

Les valeurs proviennent de la configuration au démarrage de la sandbox : un changement de modèle est effectif au prochain démarrage. En l'absence de valeur, `unknown` est écrit, et le hook ne bloque jamais un commit. Les hooks Git du projet restent actifs : le dispatcher de codebox délègue vers eux (y compris un `core.hooksPath` local au repo, style husky).

Le hook `pre-push` refuse un push si un jeton de forge en clair (`ghp_`, `gho_`, `ghu_`, `ghs_`, `ghr_`, `github_pat_`, `glpat-`) apparaît dans l'environnement, dans l'URL du remote ou dans les lignes ajoutées par les commits poussés. Le message indique seulement l'endroit, jamais la valeur. Le placeholder du proxy (`$MSB_...`) n'est pas concerné. Les hooks `pre-push` du projet sont appelés ensuite. Ce hook bloque le push, pas l'envoi du jeton : Git contacte le remote, et envoie les identifiants présents dans l'URL, avant de lancer le hook. Les vraies protections sont ailleurs : aucun jeton de forge dans la sandbox, et un filtrage strict des sorties réseau.

## Répertoire de travail

Sans `WORKSPACE_DIR` explicite, la racine du projet courant est utilisée : Microsandbox en transfère une copie filtrée vers la sandbox ; agent-vm la monte sur `/workspace`. Pour choisir une autre source/racine :

```bash
export WORKSPACE_DIR="$HOME/Code/mon-projet"
codebox
```

`PROJECT_DIR` reste accepté mais est déprécié (un avertissement le signale).

## Barre d'état (OpenCode et Pi)

En isolation `full` (mode par défaut), codebox installe automatiquement une barre d'état dans le répertoire global de l'agent dans la sandbox (`~/.config/opencode/plugins/codebox-status/` pour OpenCode, `~/.pi/agent/extensions/codebox-status/` pour Pi), en dehors du repo du projet : aucune question supplémentaire n'est posée pendant `codebox init` et l'écran de confiance projet ne s'applique pas.

Sur **Albert API**, trois lignes s'affichent sous la zone de saisie :

```text
Albert API · gpt-oss-120b · medium │ mon-projet (main)
Contexte ███░░░░░░░ 31% │ RPM ██░░░░░░░░ 12/50 │ TPM ████████░░ 200k/246k
Session 481k tok · ≈ 0,1 gCO2e │ Jour ███░░░░░░░ 167/500 req · 4,8 gCO2e
```

- **Ligne 1** : plateforme, modèle actif, niveau de réflexion (masqué s'il n'y en a pas), dossier du projet et branche Git. Elle se met à jour lors d'un changement via `/model`.
- **Ligne 2** : part de la fenêtre de contexte utilisée, puis débits RPM et TPM contre les quotas du compte. Les jauges passent à l'orange à 70 % et au rouge à 90 %.
- **Ligne 3** : tokens et empreinte CO2 estimée de la session, puis requêtes du jour contre la limite journalière (RPD) et CO2 du jour via `GET /v1/me/usage`. Si l'appel échoue, la ligne affiche `usage Albert indisponible` sans interrompre l'agent.

Les limites et compteurs restants sont lus sur `GET /v1/limits` (OpenGateLLM 0.9.3+) avec la clé du projet, en passant par le proxy de secrets vers `albert.api.etalab.gouv.fr`. Tant que l'instance Albert API ne sert pas `/v1/limits`, la barre utilise la grille publique (avec comptage local sur 60 secondes) et ajoute `(grille publique)`.

Sur les autres plateformes (Mistral AI, plateforme compatible OpenAI), deux lignes s'affichent sans appel d'usage : plateforme, modèle, dossier et branche, puis contexte et tokens de la session.

**Limites connues :** les tokens locaux sont estimés à environ 4 caractères par token ; avant OpenGateLLM 0.9.3, les compteurs RPM/TPM reflètent la session courante alors que les quotas Albert portent sur tout le compte ; l'usage du jour (`/v1/me/usage`) est enregistré par Albert avec un délai de 3 à 10 minutes.
