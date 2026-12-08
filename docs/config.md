# Configuration

Ce document décrit la configuration de codebox : premier lancement, sources
et précédence, variables d'environnement, fichiers gérés, skills et MCP,
modèle OpenCode, et transition depuis la configuration legacy `.env`. La
[sécurité du workspace](workspace-security.md) et la
[protection des identifiants](credentials.md) sont traitées dans des pages
dédiées.

## Principe

La configuration est résolue champ par champ, sans mutation de l'environnement du
processus et sans lecture implicite de fichier. Chaque champ porte sa
provenance. Les secrets n'entrent jamais dans les fichiers gérés : les
identifiants sont référencés par nom (`credentialRef`) et stockés séparément
(voir [Identifiants et secrets](credentials.md)).

## Précédence (champs non secrets)

Du plus fort au plus faible :

1. Flags explicites (`--runtime`, etc.)
2. Environnement nommé (`CODEBOX_*`)
3. Manifeste projet (`.codebox/project.json`)
4. Réglages utilisateur globaux (`settings.json`)
5. Valeurs intégrées par défaut

Une valeur explicitement vide gagne sur toute source inférieure : elle signifie
« désactivé », comme le mot de passe serveur vide dans le chemin legacy. La
présence d'une valeur est distinguée de son absence (`Set`).

Seules les variables nommées `CODEBOX_*` sont lues par le nouveau résolveur.
Les variables legacy non préfixées (`RUNTIME`, `ISOLATION`, `WORKSPACE_DIR`,
`ALBERT_API_KEY`, …) conservent leur sens documenté pendant l'intervalle de
dépréciation, mais n'entrent pas dans la nouvelle résolution.

La résolution des clés au démarrage est détaillée dans
[Identifiants et secrets](credentials.md). Chaque provider peut porter une
`credentialRef` explicite, prioritaire sur sa variable d'environnement et son
entrée fixe legacy. Pour Mistral AI et une plateforme compatible OpenAI, la
variable legacy lue sans référence explicite est respectivement
`MISTRAL_API_KEY` et `OPENAI_COMPATIBLE_API_KEY`. Les références non-Albert sont
liées au provider et à l'hôte (`<kind>:<host>`) : une référence destinée à un
autre provider ou hôte est refusée avant toute lecture du trousseau.

## Fichiers gérés

| Fichier | Rôle | Version de schéma |
|---|---|---|
| `~/.config/codebox/settings.json` | Réglages globaux utilisateur (sans secrets) | 2 |
| `.codebox/project.json` | Manifeste projet (sans secrets, sans chemins absolus du poste) | 8 |
| `.codebox/lock.json` | Verrou : révisions et digests des éléments pinnés | 3 |

## Ports publiés Microsandbox

Le champ `ports` de `.codebox/project.json` liste les redirections TCP du poste
vers la sandbox. Il se modifie à la main dans le manifeste : aucune commande ne
l'écrit. Chaque entrée associe un port du poste (`host`) à un port de la
sandbox (`guest`). Par exemple, pour rediriger `127.0.0.1:8080` vers le port 80
de la sandbox :

```json
"ports": [{ "host": 8080, "guest": 80 }]
```

Un port vaut de 1 à 65535, un port du poste n'apparaît qu'une fois et le port
4096, réservé au backend OpenCode, est refusé des deux côtés. Une liste
invalide fait échouer le lancement. Le manifeste ne contient ni chemin du poste
ni secret, et `codebox init --replace` conserve ce champ.

Aucun port de preview n'est publié par défaut pour les nouvelles sandboxes afin que plusieurs projets puissent tourner en parallèle sans collision. Ajoutez les ports voulus dans le champ `ports` (les sandboxes déjà créées par une version antérieure conservent leurs redirections jusqu'à recréation). Les redirections sont TCP et liées à `127.0.0.1`, jamais à toutes les interfaces.

Microsandbox fixe ses ports publiés à la création de la sandbox. Une
modification du champ `ports` n'est donc pas appliquée par `restart` : le
lancement suivant la signale comme nécessitant une recréation
(`codebox recreate --microsandbox`). Cette recréation détruit les sessions,
outils installés et fichiers propres à la sandbox ; confirmer la perte avant de
l'exécuter.

## Premier lancement

Le premier `codebox` dans un projet, comme `codebox init` en interactif, affiche
un écran d'accueil puis trois étapes : `[1/3]` provider et clé, `[2/3]` modèles,
`[3/3]` skills. Le choix du provider et des modèles est fait pour chaque projet
(les cinq modèles Albert recommandés sont cochés par défaut, avec DeepSeek V4
Flash comme modèle principal) ; les clés déjà enregistrées sur le poste sont
réutilisées sans être resaisies, et une ligne le signale (« Clé Mistral AI déjà
enregistrée sur ce poste : réutilisée. »), y compris une clé restée dans le
trousseau après un effacement de l'état local, si elle est enregistrée pour
cette plateforme et cet hôte exactement. Sur un poste déjà configuré, un
nouveau projet propose d'abord « Reprendre la configuration de ce poste ? »
(plateformes connues sur ce poste, skills du dernier projet) ; « Non » ouvre
les trois étapes. Aucune skill ni aucun MCP n'est
présélectionné et une sélection vide est validée directement. L'agent
(OpenCode) et la sandbox (Microsandbox) ne sont pas demandés ; GitHub s'active
avec `codebox init --github` et le navigateur de test avec
`--mcp chrome-devtools` ou `codebox --browser`. Le modèle principal, le
stockage des skills, l'isolation et les ressources se changent ensuite en ligne
de commande, par exemple
`codebox init --replace --model <plateforme/modèle> --cpus 4 --memory-mb 8G --yes`.
Le runtime Microsandbox est téléchargé automatiquement au premier lancement,
pas pendant la configuration.

Pour Albert API, l'écran des modèles présente les cinq modèles
retenus ; lorsqu'aucune liste explicite n'est enregistrée dans le projet ni dans
les réglages globaux, les cinq modèles Albert retenus sont tous exposés dans
`/models` d'OpenCode avec DeepSeek V4 Flash par défaut. Pour Mistral AI et une
plateforme compatible OpenAI, il lit le catalogue brut de la plateforme à
l'exécution. La disponibilité Albert vient du catalogue Albert API ; un modèle
absent est marqué indisponible et ne peut pas être choisi. Si un catalogue est
injoignable, la sélection actuelle est conservée. Les modèles cochés sont
enregistrés dans le manifeste du projet (`models` dans `.codebox/project.json`)
et sont proposés par `/models`
dans OpenCode. Un seul modèle est par défaut, toutes plateformes confondues. Si
`CODEBOX_MODEL` ou le manifeste du projet impose un autre modèle, ce modèle est
aussi exposé pour que le lancement reste possible. Le choix par défaut peut
ensuite être modifié avec `codebox init --replace --model <plateforme/modèle> --yes`.

OpenCode exige que chaque objet `limit` définisse à la fois `context` et
`output`. codebox n'écrit cet objet que lorsque les deux valeurs sont
connues. Si l'une manque dans les métadonnées du modèle, il omet tout l'objet :
aucune limite n'est inventée, et les valeurs par défaut d'OpenCode s'appliquent.

Les plateformes connectées sont enregistrées dans `settings.json`
(`providers`) : leur type, leur nom, leur référence d'identifiant éventuelle et,
pour une plateforme compatible OpenAI, son URL de base. Le manifeste du projet
peut enregistrer cette même liste pour choisir le provider par projet ; à son
absence, les réglages utilisateur restent la source de compatibilité. Les clés
restent dans le trousseau, jamais dans ces fichiers. Albert API et
Mistral AI ont une URL fixe : une URL personnalisée est refusée pour que la clé
ne puisse pas être envoyée à un autre hôte. Pour une plateforme compatible
OpenAI, l'URL doit être en `https`, sans identifiants, requête, fragment ni port
non standard ; son hôte devient la seule destination autorisée pour la clé. Les
hôtes des plateformes configurées doivent être disjoints.

Pour un script ou la CI, le parcours interactif n'a pas de second rendu par
questions sur stdin : il faut fournir les options et `--yes`. `--provider`
(répétable : `albert`, `mistral`, `openai-compatible`, `local`) choisit une connexion
enregistrée sur le poste pour ce projet. Par exemple :

```bash
codebox init --root . --provider albert --harness opencode \
  --runtime microsandbox --clear-skills --clear-mcps --yes
```

Règles du flux :

- **Aucune saisie avant un bloqueur fatal.** La virtualisation et le disque
  sont vérifiés avant toute invite : la clé n'est jamais demandée sur un
  poste qui ne peut pas exécuter le runtime.
- **Introduction sur un premier lancement.** Un setup neuf affiche l'écran
  d'introduction (bannière, durée estimée, les trois étapes) et attend Entrée
  avant la première question. Un setup repris ne le réaffiche pas. Une
  configuration déjà terminée et relancée volontairement affiche à la place un
  message de reconfiguration avec les valeurs enregistrées comme défauts. L'écran
  n'est montré que si l'entrée et la sortie sont toutes deux un terminal : sur
  une exécution non interactive, il est omis plutôt que d'attendre une touche
  qui ne viendra pas.
- **Reprise.** Un setup interrompu reprend là où il s'est arrêté (journal
  d'état du poste) — les identifiants déjà stockés ne sont pas redemandés.
- **Rejet ≠ réseau.** Une clé refusée (401/403) est signalée et **redemandée
  sur place**, avec le lien de création de clé : un refus ne fait jamais
  quitter l'assistant. Un endpoint injoignable laisse le choix entre réessayer
(`R`) et continuer sans vérifier (`C`) ; en continuant, la clé est stockée
  avec un avertissement, sans être vérifiée. Aucun appel d'inférence n'est
  effectué pour valider.
- **GitHub sans pénalité.** Ignorer l'identifiant GitHub ne bloque rien ;
  un identifiant stocké reste inactif jusqu'à l'activation explicite du
  workflow GitHub pour un projet Microsandbox.
- **Trousseau indisponible = choix explicite.** Un Secret Service absent
  propose le repli fichier consenti (`--fallback`), jamais une création
  silencieuse.

**Un fichier `.env` n'est pas lu.** codebox lit l'environnement du processus : exporte les variables dans ton shell (ou dans le gestionnaire de secrets de ton choix), et passe les réglages ponctuels par des flags.

```bash
export ALBERT_API_KEY=ta-clé          # ou : codebox auth add albert
codebox                             # Microsandbox, isolation full, racine du projet
```

C'est volontaire : un `.env` non versionné dans le répertoire courant rendait le lancement dépendant d'un fichier invisible (et de son contenu en secrets), et deux invocations du même binaire pouvaient se comporter différemment. Si tu as un `.env` d'une installation précédente, exporte ses réglages dans ton shell et range la clé dans le trousseau :

```bash
codebox auth add albert             # la clé va dans le trousseau
```

Un `.env.example` reste dans le repo comme **gabarit documentaire** : il liste les variables et leurs défauts, il n'est jamais lu.

## Variables d'environnement

| Variable | Requise | Valeur par défaut | Rôle |
| --- | --- | --- | --- |
| `ALBERT_API_KEY` | oui | aucune | Clé utilisée par le provider Albert API. Ne la commite jamais. |
| `RUNTIME` | non | `microsandbox` | Runtime préféré : `microsandbox` ou `agent-vm`. Un flag explicite reste prioritaire. Microsandbox est le défaut sur toutes les plateformes, parce que c'est le runtime à workspace isolé. |
| `ISOLATION` | non | `full` | Frontière d'exécution de l'agent : `full` (tout l'agent, TUI et identifiants compris, tourne dans la sandbox) ou `backend` (le serveur tourne dans la sandbox et le TUI s'y attache depuis le poste). Le défaut est `full` : le parcours à zéro option est celui où l'agent reste dans la sandbox. Un flag explicite reste prioritaire. |
| `WORKSPACE_DIR` | non | racine du projet | Répertoire de travail du projet. En Microsandbox c'est la **source** du contenu transféré, filtré, vers la sandbox (voir [Sécurité du workspace](workspace-security.md)) ; pour agent-vm c'est le répertoire **monté** sur `/workspace`. Un chemin relatif est résolu depuis le répertoire de lancement. Un `WORKSPACE_DIR` explicite est toujours honoré tel quel. |
| `PROJECT_DIR` | non | — | Ancien nom de `WORKSPACE_DIR`, encore accepté avec un avertissement. Ne pas utiliser dans une nouvelle configuration. |
| `OPENCODE_SERVER_USERNAME` | non | `opencode` | Identité fixe d'OpenCode v2 : seule la valeur `opencode` est acceptée au démarrage en mode backend. |
| `OPENCODE_SERVER_PASSWORD` | non | mot de passe aléatoire, généré au premier lancement (`~/.local/state/codebox/backend-password`) | Mot de passe HTTP du backend. OpenCode v2 exige une valeur non vide en mode backend ; la valeur est transmise aux processus par `OPENCODE_PASSWORD`, jamais par les arguments. Une variable `OPENCODE_PASSWORD` héritée ne remplace pas ce réglage codebox. |
| `CODEBOX_HARNESS` | non | `opencode` | Agent exécuté dans la sandbox : `opencode` ou `pi`. Prioritaire sur le manifeste du projet. Un agent inconnu est refusé au lancement plutôt que remplacé silencieusement. |
| `CODEBOX_START_TIMEOUT` | non | `300` | Délai maximal, en secondes entières positives, pour attendre que le backend soit prêt avant d'attacher le TUI. En mode full, ce délai mesure aussi l'inactivité de l'installation : chaque avancement du journal le réinitialise, avec un plafond total de 30 minutes. |
| `CODEBOX_CPUS` | non | `2` (réduit à `1` sur un poste de deux CPU ou moins) | Nombre de processeurs alloués à la sandbox Microsandbox, jusqu'au nombre de processeurs logiques détectés sur le poste. L'utilisation de tous les CPU déclenche un avertissement ; une valeur supérieure est refusée. Si un seul CPU est disponible, il est sélectionné automatiquement. Prioritaire sur le manifeste du projet. |
| `CODEBOX_MEMORY_MB` | non | `4096` Mio (abaissé pour laisser 25 % de mémoire au poste si nécessaire) | Mémoire allouée à la sandbox Microsandbox. Accepte un nombre entier en Mio ou un nombre en Gio, par exemple `4096`, `4G` ou `2.5G` (`G` = 1024 Mio). Le plafond est la mémoire du poste détectée ; une valeur supérieure est refusée. Un avertissement est affiché à partir de 80 % de la mémoire du poste. Prioritaire sur le manifeste du projet. |
| `MSB_HOME` | non | `~/.microsandbox` | Racine du runtime et de l'état Microsandbox gérés. |
| `MSB_PATH` | non | runtime géré | Chemin direct vers un binaire `msb` fourni manuellement. À définir avec `MSB_LIBKRUNFW_PATH`. |
| `MSB_LIBKRUNFW_PATH` | non | runtime géré | Chemin direct vers la bibliothèque `libkrunfw` fournie manuellement. À définir avec `MSB_PATH`. |
| `AGENT_VM_TEMPLATE` | non | `agent-vm-base` | Template Lima servant de base à la VM agent-vm. Sous ce nom par défaut, codebox le construit s'il est absent ; tout autre nom désigne un template que vous maintenez, qui n'est jamais construit ni remplacé. Sans effet sur les autres runtimes. |
| `AGENT_VM_VM` | non | `opencode-agent-vm` | Nom de la VM Lima gérée par codebox. Sans effet sur les autres runtimes. |
| `AGENT_VM_IMAGE` | non | `template://debian-12` | Image Lima utilisée pour créer le template de base. La valeur par défaut est pinnée sur une version précise, car l'alias `template://debian` suit le Debian courant et changerait la sandbox lors d'une mise à jour de Lima. Pour désigner un template intégré à Lima, la forme dépend de la version de Lima : jusqu'à la 1.x, seules les deux barres obliques fonctionnent (`template:debian-12` échoue avec « identifier must not be empty ») ; depuis la 2.0, les deux écritures sont acceptées. Les autres emplacements acceptés par `limactl create` fonctionnent tels quels : URL `https://`, `file://` ou chemin local. L'image est vérifiée avant la reconstruction du template de base, donc avant que l'ancien template ne soit supprimé ; `agent-vm doctor` la vérifie aussi. La vérification est ignorée si votre `limactl` est antérieur à 1.1.0, qui ne sait pas valider un emplacement. Sans effet sur les autres runtimes. |
| `AGENT_VM_DISK_GB` | non | `20` | Taille du disque du template de base, en Go. Lima ne sait agrandir un disque que dans ce sens : prévoir large. Sans effet sur les autres runtimes. |
| `AGENT_VM_MEMORY_GB` | non | `4` | Mémoire du template de base, en Go. Sans effet sur les autres runtimes. |
| `AGENT_VM_CPUS` | non | `2` | Nombre de processeurs du template de base. Sans effet sur les autres runtimes. |

## Priorité et prise d'effet

- **Le `.env` n'est plus lu.** Le lancement dépendait d'un fichier non versionné du répertoire courant — exactement le genre de fichier qui porte des secrets et que le workspace isolé existe pour tenir hors de la sandbox — et deux invocations du même binaire pouvaient se comporter différemment. Les variables **exportées** sont lues.
- `--microsandbox` ou `--agent-vm` prime sur `RUNTIME`.
- `--isolation backend|full` prime sur `ISOLATION` ; un flag explicite reste utilisable même si `ISOLATION` contient une valeur invalide.
- Sans `WORKSPACE_DIR`, le **répertoire de travail est la racine du projet**. Pour agent-vm, cela change ce qui est monté : le montage devient le projet lui-même au lieu de `./workspace`, et donc la porte de sécurité de ce runtime (qui refuse un workspace contenant un `.env`, puisqu'il le monte) porte désormais sur le projet. En Microsandbox il n'y a pas de montage : changer la source prend effet au `workspace sync` suivant, sans recréation.
- Le **dimensionnement de la sandbox** (`CODEBOX_CPUS`, `CODEBOX_MEMORY_MB`) est figé à la création de la sandbox : le runtime ne redimensionne pas une sandbox en cours. Une valeur enregistrée dans le manifeste du projet qui change est donc signalée comme nécessitant une recréation, jamais ignorée en silence.
- Le dimensionnement CPU et mémoire est plafonné à **100 % de la capacité du poste détectée** pendant l'initialisation et avant chaque lancement, y compris pour les valeurs provenant d'un manifeste ou de variables d'environnement. La revue avertit si la sandbox utilise tous les processeurs logiques ou au moins 80 % de la mémoire du poste ; Apply confirme ces choix. Un parcours non interactif à risque exige `--yes`. Si un seul CPU entier est disponible, il est choisi automatiquement et le TUI l'indique.
- Le niveau d'isolation est figé à la création de la sandbox Microsandbox : ses scripts de démarrage sont persistés et ne peuvent pas être réécrits. Basculer `ISOLATION` sur une sandbox existante est refusé avec un message ; `codebox recreate --microsandbox` la recrée dans le mode demandé.
- Une modification des identifiants HTTP nécessite `codebox stop`, puis un nouveau lancement pour redémarrer le backend avec les nouvelles valeurs.

Les montages de workspace et leur recréation sont expliqués dans [Utilisation](usage.md).

## Skills de projet

Les skills sélectionnés pendant `codebox init` sont pinnés à une révision
du repo `etalab-ia/skills`. En mode versionné, les IDs sont dans
`.codebox/project.json`, et le commit source avec le SHA-256 de chaque
archive sont dans `.codebox/lock.json`. Chaque archive inclut la licence
amont MIT. Les archives vérifiées sont conservées dans le cache utilisateur :
le lancement lit uniquement le lock et ce cache, sans
suivre une branche distante ni exécuter d'installateur côté poste.

Dans la sandbox Microsandbox, les fichiers sont installés sous le répertoire
skills global d'OpenCode (`$XDG_CONFIG_HOME/opencode/skills`, ou
`~/.config/opencode/skills`). Les skills restent hors du checkout de la sandbox ; une
collision avec un skill existant est refusée sans l'écraser. Les archives sont
limitées aux fichiers réguliers : symlinks, chemins traversants, doublons,
archives corrompues et contenu modifié après installation font échouer la
préparation.

La commande interactive `init` présente le catalogue officiel et les entrées
expérimentales explicitement marquées. En script, répéter `--skill` pour chaque
sélection :

```bash
codebox init --root . --skill official/rgaa --skill official/anssi-guides --yes
codebox init --root . --skill experimental/rag-parse --yes
codebox init --root . --clear-skills --replace --yes
```

La désélection se fait avec
`--clear-skills`. Le mode versionné ajoute uniquement une zone bornée gérée
dans `AGENTS.md`; tout le texte hors de cette zone est préservé. Sur le
runtime Microsandbox, cette zone existe même sans skill sélectionné : elle
porte des instructions permanentes (notamment le bind `0.0.0.0` requis côté
sandbox pour qu'un serveur de développement soit joignable via le forward de
port du poste). Sur les autres runtimes, qui n'ont pas ce forward, la zone ne
contient que les skills pinnés et n'est pas créée sans sélection. Avec
`--local-only-skills`, IDs et pins sont stockés dans l'état du poste de l'instance,
et aucun texte de skill n'est ajouté au checkout. Si le projet avait auparavant
une zone gérée versionnée dans `AGENTS.md`, son retrait est montré avant Apply;
le texte utilisateur hors de cette zone reste intact. Pour changer la
sélection ou les pins après création de la sandbox, recrée explicitement
l'environnement après avoir exporté les éventuels changements de la sandbox.
Le passage du mode versionné au mode local-only ne rafraîchit pas la copie
isolée d'`AGENTS.md` de la sandbox. Si elle porte encore des skills pinnés,
`start` et `attach` refusent de poursuivre : exporte les changements de la sandbox,
puis lance `codebox workspace sync` ou recrée la sandbox. La seule présence
des instructions permanentes sans skills pinnés ne bloque rien.

Chaque fichier porte un `schemaVersion`. Un schéma plus récent que la version
supportée par le binaire est une erreur explicite (mettre à jour codebox), pas
une lecture approximative. Les champs à allure de secret (`apiKey`, `token`,
`password`, `secret`, `credentials`) sont rejetés au parse : seule la forme
`credentialRef` est acceptée. Les écritures sont atomiques (temporaire + rename).

La valeur référencée par `credentialRef` vit dans le trousseau natif de l'OS
(Keychain, Gestionnaire d'identifiants, Secret Service), géré par
`codebox auth` (voir [Identifiants et secrets](credentials.md)). Sur les postes sans trousseau natif, un repli fichier
`0600` existe mais n'est jamais créé sans consentement explicite
(`codebox auth add --fallback`).

## Modèle et configuration OpenCode

La configuration OpenCode effective est composée au lancement : l'asset
embarqué (provider Albert, permissions) fusionné avec la couche gérée
(`OPENCODE_CONFIG_CONTENT`), qui porte les champs managés : `model` et la liste
des modèles autorisés. OpenCode fusionne le
contenu inline en dernier
([contrat D-001](decisions/2026-09-23-opencode-configuration-contract.md)) ;
la config projet et la config utilisateur survivent champ par champ en
dessous. Précédence de la sélection : `CODEBOX_MODEL` > `model` du
manifeste projet > `defaultModel` des réglages utilisateur > valeur intégrée
(`albert/deepseek-v4-flash`). `settings.json` conserve le modèle par défaut
(`defaultModel`) et la liste des modèles autorisés (`models`). Une référence de
modèle est `plateforme/modèle` pour Mistral AI, une plateforme compatible
OpenAI ou un serveur local (`local/<modèle>`) ; une valeur sans préfixe géré reste un identifiant Albert (y compris
lorsqu'il contient un `/`, comme `openai/gpt-oss-120b`). Chaque plateforme
connectée reçoit son propre bloc provider dans `OPENCODE_CONFIG_CONTENT`, avec
la variable d'environnement qui porte sa clé (`ALBERT_API_KEY`,
`MISTRAL_API_KEY`, `OPENAI_COMPATIBLE_API_KEY`) ou sans clé pour `local` ; un bloc Albert embarqué est
retiré quand Albert API n'est pas connectée. Un conflit entre
un champ managé et la config projet est affiché en diff avant lancement (la
valeur gérée gagne) : si la config projet définit `model` différemment, les
deux valeurs sont affichées (l'inverse serait un écrasement invisible).

Dans `codebox init`, le récapitulatif interactif présente en français les
skills, les MCP, GitHub, la sandbox et le modèle. La liste des fichiers créés
ou modifiés distingue ceux du projet de ceux conservés sur ce poste. La touche
**d** affiche le diff de la seule section codebox d'`AGENTS.md` (en mode
accessible, choisissez l'option numérotée « Afficher ou masquer le détail ») ;
le texte utilisateur hors de cette section reste intact. Les hashes sha256
sont masqués, mais les révisions pinnées des skills restent visibles. Un
remplacement affiche aussi les valeurs de la configuration existante avant
**Appliquer**. **Modifier** rouvre les questions avec les réponses conservées
et **Quitter** n'écrit rien.
Le mode `init --yes` conserve la revue détaillée, notamment les révisions et
hashes sha256 des skills.

Les réglages techniques (type de sandbox, isolation, processeurs, mémoire,
modèle principal, serveur local) ne sont pas demandés pendant le parcours. Ils
se passent en options de `codebox init` : `--runtime`, `--isolation`, `--cpus`,
`--memory-mb`, `--model` et `--local-server`. Sur un projet déjà configuré,
ajouter `--replace` ; les réglages non précisés reprennent les valeurs du
manifeste. `CODEBOX_MODEL` conserve sa priorité au lancement. La référence
d'identifiant Albert n'est pas demandée dans l'assistant ; `--credential-ref`
reste disponible.

### Agent (OpenCode et Pi)

L'agent est le logiciel exécuté dans la sandbox. `init`
l'enregistre dans le champ `harness` du manifeste projet et le lancement le
relit ; `CODEBOX_HARNESS` reste prioritaire pour un essai ponctuel.

- `opencode` (défaut) : l'agent historique, avec ses greffons, ses skills et ses MCP.
- `pi` : [Pi](https://github.com/badlogic/pi-mono), un agent en terminal plus léger,
  installé dans la sandbox à une version pinnée par codebox.

Pi n'a pas de mode serveur : il exige l'isolation complète, où l'agent, sa
configuration et ses sessions restent dans la sandbox. L'assistant refuse
la combinaison Pi et isolation partielle, et le lancement la refuse aussi. Sa
configuration (`models.json`, `settings.json`, `mcp.json`) est écrite dans
`~/.pi/agent` de la sandbox à partir des mêmes plateformes d'inférence ;
`mcp.json` ne déclare aucun serveur, le navigateur `chrome-devtools` restant
propre à OpenCode. Les skills de projet sont installés dans `~/.pi/agent/skills`.

Le script de préparation d'une sandbox est figé à sa création, comme son image :
changer d'agent recrée donc la sandbox, ce qui détruit les sessions et
les fichiers propres à la sandbox. Un projet qui reste sur OpenCode garde sa
révision et n'est pas recréé.

Un projet Pi écarte les modèles dont les appels d'outils en flux ne sont pas
fiables (#347). `qwen3-coder` est retiré de la liste que Pi reçoit et le repli
d'un projet Pi qui n'a choisi aucun modèle est `deepseek-v4-flash`, le premier
modèle retenu que Pi peut exécuter. Une sélection explicite de `qwen3-coder`
pour un projet Pi est refusée, d'abord à la question du modèle puis au
lancement, avec son motif : le projet enregistre un modèle qu'il peut exécuter,
ou aucun. OpenCode continue de proposer `qwen3-coder` sans changement ; les
connecteurs MCP, eux, ne s'appliquent qu'avec OpenCode, sans pont prévu pour Pi
(#346). Mesures, dates et limites :
[`docs/decisions/2026-11-09-pi-harness.md`](decisions/2026-11-09-pi-harness.md).

La sélection des modèles du premier lancement (`[2/3]`) lit le catalogue
Albert. Les modèles `text-generation` et les modèles de chat multimodaux connus
sont listés, sans les modèles spécialisés en OCR ; le catalogue en échec réseau
retombe sur le dernier-known-good persisté dans l'état du poste. Une sélection
absente du catalogue est signalée, jamais effacée.

**Confiance locale :** les entrées de projet qui exécutent du code au chargement d'OpenCode — plugins déclarés, plugins auto-découverts (`.opencode/plugin/*.js|ts` — ils s'exécutent **sans déclaration**), commandes MCP locales, destinations MCP distantes — exigent une approbation locale avant le premier `start` du projet :

```bash
codebox trust status   # ce que le projet déclare, ce qui est approuvé, ce qui a changé
codebox trust approve  # approuve le contenu actuel de chaque entrée
```

L'approbation est liée au **contenu** (hash par fichier) : un fichier modifié est de nouveau non approuvé, un nouveau plugin apparaissant nécessite sa propre approbation. L'enregistrement vit dans l'état du poste (`~/.local/state/codebox/projects/<projet>/opencode-trust.json`), jamais dans le repo — un clone n'apporte pas sa confiance avec lui. Les liens symboliques sont refusés à l'approbation (un chemin repointable n'est pas un contenu pinné).

## MCP navigateur

Le seul MCP géré est le navigateur de test `chrome-devtools`, un processus
local à la sandbox. Il ne fonctionne qu'avec OpenCode sur Microsandbox. Il
s'active pour le projet ou pour un seul lancement :

```bash
codebox init --root . --mcp chrome-devtools --yes   # enregistré dans le manifeste
codebox --browser                                   # ce lancement seulement
```

`--clear-mcps` retire les MCP gérés du projet. L'assistant `init` n'a pas
d'écran MCP : un nouveau projet n'en a aucun. Le manifeste ne contient que
l'identifiant, et la configuration générée est injectée dans OpenCode sans
modifier les fichiers du projet ; les entrées personnalisées portant un nom
différent restent intactes. `codebox --browser` n'écrit rien dans le manifeste
et il est refusé avec Pi ou avec agent-vm.

Un manifeste qui liste encore un connecteur retiré du catalogue continue de se
charger : l'entrée reste inactive, et une nouvelle sélection (`--mcp`) la
refuse.

La sélection compose cet outil dans OpenCode sans démarrer de navigateur sur
le poste. Chrome DevTools se connecte au serveur de débogage lié à
`127.0.0.1:9222` dans cette même sandbox.

### Ce que l'outil envoie hors de la sandbox

Chrome DevTools MCP active par défaut deux envois vers Google, que codebox
désactive explicitement (#370) :

- des statistiques d'usage (taux de réussite des appels d'outils, latences,
  informations d'environnement), désactivées par `--no-usage-statistics` ;
- les **URL relevées dans les traces de performance**, envoyées à l'API CrUX
  pour obtenir des données de terrain, désactivées par `--no-performance-crux`.
  Ces URL décrivent le projet testé : noms d'hôte internes, chemins de recette
  ou paramètres de requête peuvent s'y trouver.

Les deux options sont passées en arguments de la commande composée, visibles
dans la configuration OpenCode de la sandbox, et non laissées à une variable
d'environnement. La vérification de mise à jour auprès du registre npm est
également désactivée (`CHROME_DEVTOOLS_MCP_NO_UPDATE_CHECKS=1`) : le paquet est
pinné, donc un avis de nouvelle version ne pourrait qu'inviter à une version
non pinnée.

Ces réglages concernent la télémétrie de l'outil lui-même. Ils ne restreignent
pas le réseau de la sandbox : le navigateur tourne dans la même sandbox que
l'agent et suit la même politique réseau, choisie par `--network` (voir
[Filtrage réseau sortant](workspace-security.md#filtrage-réseau-sortant-microsandbox)).
En mode `strict`, le mode par défaut, la sortie est refusée par défaut : le
navigateur ne peut pas ouvrir un site externe. Il n'atteint que le DNS de la
passerelle, les endpoints des plateformes d'inférence configurées (et le port
du serveur de modèle local) et les hôtes des liaisons explicitement
approuvées. Le mode `--network registries` ajoute seulement les registres de
paquets en HTTPS. Le mode `--network open` ouvre l'Internet public, en
maintenant le blocage des réseaux privés, du loopback, du link-local et des
métadonnées cloud.

Le profil navigateur est séparé de la sandbox légère : Debian bookworm-slim est
pinné par digest, avec Chromium `154.0.8037.92` (amd64) / `154.0.8037.57`
(arm64), `fonts-liberation` `1:1.07.4-11`, Node.js
`22.14.0` et Chrome DevTools MCP `1.10.1`. Le
provisioning vérifie les hashes et marqueurs avant de déclarer le profil
prêt. Les paquets navigateur sont téléchargés lors du premier démarrage du
profil ; l'initialisation n'installe ni ne redémarre rien dans une sandbox en
cours. Un changement de profil d'image demande une recréation explicite, qui
efface l'état de la sandbox : exporter d'abord les éventuels changements non exportés.

L'accès au serveur local de développement est possible seulement si ce serveur
est joignable depuis la sandbox. Aucun tunnel automatique vers `localhost` du
poste n'est fourni. La qualification réelle du profil doit être exécutée sur
macOS arm64 et x86_64 ; le passage sur le runtime hôte Linux/KVM reste également
à qualifier.

## `codebox config`

- `codebox config explain` : affiche chaque champ géré avec sa valeur
  effective et sa source. Lecture seule ; n'affiche jamais de valeur secrète.

## Transition legacy

Le fichier `.env` n'est plus lu du tout : `LoadConfigEnvQuiet`
résout la configuration depuis l'environnement du processus sans charger `.env`
automatiquement. Les variables non préfixées restent lues depuis l'environnement
pour l'instant ; leur retrait est prévu dans la première version mineure qui
suit l'achèvement du réglage par défaut entièrement typé.

## Compatibilité

`LoadConfig` garde le comportement « déjà exporté gagne », mais **ses défauts
ont changé** : `RUNTIME` vaut `microsandbox` (au lieu d'aucun défaut), et
`ISOLATION` vaut `full` (au lieu de `backend`). `WORKSPACE_DIR` n'a plus de
valeur par défaut dans le fichier : le lancement utilise la racine du projet
découverte quand rien n'est configuré, et un `WORKSPACE_DIR` explicite est
honoré tel quel (`Config.WorkspaceDirSet` enregistre cette provenance).

## Serveur de modèles local (Microsandbox uniquement)

Un serveur compatible OpenAI tournant sur le poste (`http://localhost:<port>/v1`,
sans clé API) est proposé directement à l'étape `[1/3]` avec le type de
provider `local`, seul ou aux côtés d'Albert API, Mistral AI ou d'une
plateforme compatible OpenAI. Ses modèles apparaissent dans la sélection de
modèles ainsi que dans `/models` (OpenCode) et `/model` (Pi).

Ports détectés par défaut : `11434` (Ollama), `1234` (LM Studio), `8080`
(`llama-server` / llama.cpp). Dans la microVM Microsandbox, `localhost` est
réécrit vers `http://host.microsandbox.internal:<port>/v1` et la politique
réseau n'ouvre que cet hôte et ce port TCP précis (jamais l'ensemble du groupe
`host`). agent-vm n'est pas pris en charge.

Configuration et retrait :

- **En interactif** : à l'étape `[1/3]` de `codebox` / `codebox init`, cochez
  **Serveur local** ; un serveur actif unique est détecté et sélectionné
  automatiquement, et ses modèles sont listés juste après. Le récapitulatif
  affiche le serveur configuré et le port du poste ouvert.
- **En ligne de commande** : `codebox init --replace --local-server auto --model local/<modèle> --yes`
  (ou un port/URL) pour l'activer ; `codebox init --replace --local-server none --model <plateforme>/<modèle> --yes`
  pour le retirer à la fois de `.codebox/project.json` et de l'approbation locale
  `~/.config/codebox/settings.json`. `--model` peut être omis si Albert reste
  connecté ou si un modèle d'une plateforme restante est déjà enregistré ; sinon
  la commande le demande, car codebox ne choisit pas de modèle à votre place.
- **Vérification de disponibilité** : au lancement et dans `codebox doctor`, un
  avertissement non bloquant signale si le serveur local configuré ne répond pas.
  Ajouter, modifier ou retirer le port du serveur local sur une sandbox
  existante exige une recréation (proposée au prochain lancement avec sauvegarde
  préalable du travail).

**Qualifié : Ollama + Microsandbox** (qualification native validée sur macOS
arm64). LM Studio et llama.cpp exposent la même API et devraient fonctionner,
sans garantie.

## DNS dans la sandbox (`CODEBOX_DNS_NAMESERVERS`, Microsandbox)

Par défaut, Microsandbox lit les serveurs DNS du poste **au démarrage** de la
sandbox. Sur certains partages de connexion (par exemple iPhone), le
poste n'expose qu'un résolveur IPv6 lien-local (`fe80::…%en0`), que
Microsandbox `v0.8.1` ne sait pas encore relayer.

Au lancement (`codebox`) et dans `codebox doctor`, codebox vérifie ce cas et
signale immédiatement le problème au lieu de laisser l'agent expirer sur
`EAI_AGAIN`. Deux contournements explicites sont disponibles :

- définir un résolveur routable sur le poste (ex. sur macOS :
  `networksetup -setdnsservers Wi-Fi 9.9.9.9 2620:fe::fe`) puis lancer
  `codebox restart` ;
- ou fixer explicitement `CODEBOX_DNS_NAMESERVERS` (liste d'adresses IP ou
  `IP:port` séparées par des virgules, ex. `CODEBOX_DNS_NAMESERVERS=9.9.9.9,2620:fe::fe`)
  lors de la création ou recréation (`codebox recreate --microsandbox`), ce
  réglage étant fixé à la création par le SDK Microsandbox.
