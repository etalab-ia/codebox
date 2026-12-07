# Identifiants et secrets

## Protection des identifiants par runtime

Le niveau d'isolation ne détermine pas à lui seul ce qu'un agent peut lire : c'est le runtime qui décide si la clé Albert est substituée à la frontière réseau ou déposée en clair dans la sandbox.


| Runtime | Injection protégée | Portée |
|---|---|---|
| Microsandbox | Oui, en `backend` **et** en `full` | La clé n'existe que côté poste ; la sandbox reçoit le placeholder `$MSB_ALBERT_API_KEY`, remplacé par le proxy réseau uniquement vers `albert.api.etalab.gouv.fr` |
| agent-vm | Non | La clé est lisible dans la sandbox, en `backend` comme en `full` |

Les clés Mistral AI et de la plateforme compatible OpenAI suivent la même règle
par runtime : substituées par le proxy vers leur seul hôte sur Microsandbox,
lisibles dans la sandbox sur agent-vm (l'acquittement
`--acknowledge-guest-credentials` couvre l'ensemble des clés d'inférence).

Sur Microsandbox, le secret est déclaré via l'API de secrets du runtime et la substitution réseau se fait à la frontière : passer en `full` place le TUI dans la microVM sans exposer la clé pour autant. Une sandbox créée par une version antérieure, qui persistait la clé en clair dans l'environnement de la sandbox, est refusée au démarrage avec la commande de recréation à lancer ; l'ancienne valeur ne peut pas être remplacée sur place. Si l'environnement de la sandbox ne peut pas être relu, le démarrage est refusé de la même façon : sans cette lecture, rien ne distingue une sandbox saine d'une sandbox qui expose encore la clé.

Sur agent-vm, les secrets ne passent jamais par la ligne de commande : en mode `full` ils sont transmis par un fichier `0600` copié dans la sandbox, et le TUI les lit depuis ce fichier. Le fichier porte aussi la configuration du provider Albert, sans quoi le TUI n'aurait pas de modèle à utiliser. Ce runtime n'a pas de proxy audité : la clé y est en clair dans la sandbox, quel que soit le niveau d'isolation. Le démarrage l'exige donc explicitement : sans `--acknowledge-guest-credentials`, `start` est refusé ; avec, l'avertissement reste affiché à chaque démarrage. Réservez-le aux travaux qui n'ont pas besoin de la clé, ou traitez la sandbox comme portant un identifiant vivant.


## Stockage global des identifiants (`auth`)

`codebox auth` stocke les identifiants globaux dans le trousseau natif de l'OS — Keychain macOS, Gestionnaire d'identifiants Windows, Secret Service Linux — jamais dans un fichier projet ni un profil shell. Les commandes :

```bash
codebox auth add [albert|mistral|openai-compatible|github|context7]   # saisie masquée interactive (ou --stdin pour un pipe)
codebox auth status                         # état du trousseau, jamais les valeurs
codebox auth remove [albert|mistral|openai-compatible|github|context7] # révocation puis suppression
codebox auth use-fallback [albert|mistral|openai-compatible|github|context7] # enregistre qu'une valeur déjà stockée vit dans le fichier
```

Le secret ne passe jamais par la ligne de commande (argv) : la saisie interactive est masquée, `--stdin` lit une ligne sur l'entrée standard. Sur les postes sans trousseau natif (Linux headless sans Secret Service), le repli `--fallback` écrit un fichier JSON `0600` dans le répertoire de configuration — **jamais créé implicitement** : sans consentement explicite (`auth add --fallback`), toute écriture échoue.

L'ordre de résolution de la clé au démarrage est détaillé plus bas. Les identifiants restent référencés par nom (`credentialRef`) dans la configuration gérée ; la valeur ne figure jamais dans `settings.json`, `project.json` ni les exports.

Un trousseau natif indisponible ou verrouillé est une erreur explicite au démarrage, jamais un repli silencieux vers le fichier : ce fichier peut détenir un identifiant périmé ou différent précisément quand l'attendu ne peut pas être vérifié. Seul un « introuvable » (aucune entrée) poursuit vers le repli consenti.

Pour que ce contrat ne rende pas inatteignable une valeur que vous avez délibérément placée dans le fichier, chaque écriture **enregistre** le stockage qui l'a reçue (état du poste, `credential-stores.json`, sans aucune valeur). Au démarrage, un identifiant enregistré comme stocké dans le fichier est lu **directement dans le fichier**, sans sonde du trousseau natif : sur un poste sans session D-Bus, un `secret-tool` incapable de démarrer ne bloque donc plus la lecture d'une valeur que vous avez stockée avec `--fallback`. Un identifiant enregistré comme natif ne change rien, puisque le trousseau natif est déjà en tête de l'ordre ci-dessous ; et sans enregistrement, l'ordre documenté s'applique tel quel, erreur explicite comprise. `auth use-fallback` enregistre ce choix pour une valeur déjà présente dans le fichier, sans redemander le secret.

La rotation est détectée sans jamais toucher la valeur : `auth add` incrémente un compteur par identifiant (état du poste, non secret), et la synchronisation compare ce compteur — remplacer une clé sur une instance saine planifie un rafraîchissement au lieu du no-op.


## Résolution de la clé Albert

Au démarrage d'un runtime, la clé Albert est résolue dans l'ordre :

1. `credentialRef` : `CODEBOX_CREDENTIAL_REF` > `credentialRef` du
   manifeste projet > celui des réglages utilisateur. Une référence qui ne
   nomme rien dans le trousseau est une erreur explicite, jamais un repli
   silencieux.
2. La variable d'environnement `ALBERT_API_KEY`.
3. L'identifiant `albert` du trousseau.

Sur Microsandbox, la valeur n'est jamais persistée : la liaison est une
référence à une variable d'environnement du poste re-résolue à chaque démarrage
(voir [le document de décision dédié](decisions/2026-09-24-microsandbox-credential-transport.md)).
Les liaisons optionnelles (`github`, `context7`) exigent une
approbation par projet (`codebox bindings approve`), enregistrée dans
l'état local du poste — jamais dans le repo.


## Références par provider et par projet

Chaque provider peut déclarer une `credentialRef` dans ses métadonnées non
secrètes. Le manifeste projet peut aussi enregistrer la liste des providers
choisis, ce qui permet à deux projets d'utiliser des providers différents tout
en réutilisant une clé déjà stockée sur le poste. La valeur reste toujours dans
le trousseau.

Pour Mistral AI et un provider compatible OpenAI, une nouvelle référence prend
la forme `<kind>:<host>` : `mistral:api.mistral.ai`, ou par exemple
`openai-compatible:openrouter.ai`. Ces références sont acceptées par
`codebox auth add` et `codebox auth remove` pour faire tourner ou révoquer la clé
réellement utilisée, avec la même révocation avant suppression que les entrées
fixes. Le provider et l'hôte doivent correspondre à
la référence ; sinon la résolution échoue avant de lire le moindre secret. Une
référence explicite absente du trousseau échoue également, sans retomber sur une
variable d'environnement ou une autre clé. Albert conserve ses références
personnalisées historiques puisque son hôte est fixe.

Sans référence explicite, le comportement historique est inchangé pour les
plateformes à hôte fixe (Albert, Mistral) et pour les réglages locaux du poste :
variable d'environnement du provider, puis entrée fixe du trousseau. En revanche,
une plateforme compatible OpenAI déclarée dans le manifeste d'un projet sans
`credentialRef` est refusée avant toute lecture d'identifiant ou requête
catalogue si les réglages locaux du poste n'utilisent pas déjà la chaîne
héritée pour exactement le même hôte canonique : un repo ne peut donc jamais
rediriger `OPENAI_COMPATIBLE_API_KEY` ni l'entrée héritée `openai-compatible`
vers un hôte non approuvé. Aucune migration ne copie une clé vers une nouvelle
entrée. La décision détaillée et les garanties de récupération sont décrites
dans [Provider et références d'identifiants par projet](decisions/2026-11-20-provider-project-credentials.md).

## Liaisons d'identifiants (`bindings`)

Sur Microsandbox, les identifiants sont injectés par le proxy de secrets : la valeur brute n'est jamais persistée (ni dans la base du runtime, ni dans l'environnement de la sandbox) — la liaison est une référence à une variable d'environnement du poste, re-résolue à chaque application et à chaque démarrage. Chaque plateforme connectée a une liaison obligatoire, limitée à son propre hôte : `ALBERT_API_KEY` vers `albert.api.etalab.gouv.fr`, `MISTRAL_API_KEY` vers `api.mistral.ai`, `OPENAI_COMPATIBLE_API_KEY` vers l'hôte de l'URL de base saisie. Ces hôtes sont disjoints : une clé ne peut jamais être substituée vers la destination d'une autre plateforme. `github` et `context7` restent **optionnelles et approuvées projet par projet** :

```bash
codebox bindings list              # liaisons connues, approbations, état du stockage
codebox bindings approve github    # autorise la liaison github pour ce projet
codebox bindings revoke github     # retire l'approbation et révoque l'instance du projet
```

L'approbation est un enregistrement local au poste (`~/.local/state/codebox/instances/<instance>/bindings.json`) : elle n'est jamais versionnée et ne voyage pas avec un clone. `codebox clean --microsandbox` la supprime avec le reste de l'état local de l'instance : un nouveau projet qui reçoit le même nom d'instance redemande l'approbation. Avec agent-vm, `codebox clean --agent-vm` ne supprime pas ce dossier, partagé avec Microsandbox : le consentement GitHub reste. Pour le retirer, lance `codebox bindings revoke github`. Les hôtes autorisés sont disjoints entre liaisons, donc une liaison ne peut pas être substituée vers la destination d'une autre.

## GitHub dans la sandbox

Le workflow est optionnel et limité à Microsandbox. Stocke d'abord le token,
puis active le workflow pendant l'initialisation du projet :

```bash
codebox auth add github
codebox init --github
```

L'approbation reste locale au poste ; elle n'apparaît ni dans le manifeste ni
dans le repo. Pour un projet déjà initialisé, utilise
`codebox bindings approve github` après avoir stocké le token. Sans
approbation locale, `gh` n'est pas installé par codebox. Pour désactiver un
accès déjà approuvé : `codebox bindings revoke github`.

Avec `--github`, aucun écran ne s'affiche : le flag vaut accord. `init`
vérifie le repo `origin`, le token et ses droits avant d'écrire quoi que ce
soit, et échoue en nommant la cause si l'un manque. Sinon, il affiche
seulement « Accord GitHub enregistré pour ce projet sur ce poste ». Le
premier lancement de `codebox` ne pose jamais la question GitHub.

Sans `--github`, `codebox init` en mode interactif pose la question GitHub
sur un écran à part, selon la situation :

- **repo et token avec les bons droits** : le repo détecté et le compte du
  token sont affichés, puis la question d'autorisation, qui répond **Oui** par
  défaut. Les droits annoncés sont réellement vérifiés : la lecture du repo,
  le rôle d'écriture, et la permission Pull requests dont dépend la pull
  request en draft promise à l'écran. Le rôle d'écriture ne suffit pas à
  lui seul : un token peut push sur le repo sans pouvoir ouvrir de pull
  request ;
- **projet non relié à GitHub** : l'écran explique que les modifications se
  récupèrent avec `codebox workspace apply`, et propose de continuer ou de
  quitter pour relier le projet ;
- **repo détecté mais aucun token enregistré** : l'écran propose d'ajouter un
  token maintenant ou de le faire plus tard ;
- **vérification impossible** : réseau injoignable ou quota GitHub atteint.
  L'écran le dit et propose `Revérifier`, plutôt que de conclure à tort à un
  problème de droits ;
- **token présent mais droits insuffisants** : l'écran distingue quatre causes
  — le token n'a pas accès au repo, il lui manque Contents et Pull requests en
  écriture, l'organisation n'a pas encore approuvé le token, ou GitHub ne
  l'accepte plus — puis propose `Revérifier` ou `Continuer sans GitHub`.

`Revérifier` relance la vérification sans quitter l'assistant : une correction
faite sur GitHub est prise en compte immédiatement, et aucune réponse déjà
donnée n'est perdue.

Au premier lancement approuvé, codebox installe GitHub CLI 2.100.0 dans la
microVM uniquement, vérifie son hash, puis teste l'authentification,
l'accès au repo et le rôle d'écriture du compte. Le checkout du poste n'est jamais monté :
la branche de la sandbox est basée sur la branche par défaut du repo. **La préparation
refuse tout fichier nouveau ou modifié de la copie filtrée par rapport à cette
branche distante.** Elle liste les chemins concernés et ne crée ni commit
automatique ni branche publiable. Copier un fichier dans la sandbox
n'autorise pas sa publication sur GitHub, même si le filtre de secrets l'accepte.
Les fichiers de configuration générés par `init` (`.codebox/project.json`,
`.codebox/lock.json` et `AGENTS.md`) qui n'existent pas encore sur la branche
distante restent lisibles dans le workspace de la sandbox mais sont exclus de
l'index Git de la sandbox via `.git/info/exclude` : ils ne bloquent pas le premier
lancement et ne deviennent jamais publiables automatiquement. En revanche, si
l'un de ces fichiers existe déjà sur la branche distante avec un contenu
différent, ou si d'autres fichiers locaux ne sont pas encore pushés, la
préparation refuse et indique de les commiter et push sur le poste avant de
relancer `codebox`.

Pour éviter que la simple mention du marqueur inerte `$MSB_GITHUB_TOKEN` dans
une sortie de commande ne déclenche un blocage `secret_policy_denied` vers le
provider d'inférence, la liaison `github` autorise uniquement le passage du
marqueur inchangé (`AllowPlaceholderFor`) vers les hôtes d'inférence configurés ;
la valeur réelle du token n'est jamais substituée ailleurs que vers GitHub.

Relis les fichiers sur ton poste et décide séparément de leur publication.
La préparation GitHub exige actuellement une copie sans ajout ni modification
par rapport à la branche distante par défaut : elle ne reprend pas une branche
de fonctionnalité divergente et ne regroupe plus les changements locaux dans un
commit. Pour continuer à travailler sans publication GitHub, retire l'autorisation
avec `codebox bindings revoke github`, puis relance `codebox`. Les fichiers et
l'historique de la sandbox sont conservés lors du refus.

**Rafraîchissement d’un environnement déjà préparé :** `workspace sync` transfère
les fichiers filtrés dans la sandbox, mais ne les committe plus automatiquement sur
la branche publiable. Cette opération s’arrête avant le `git add` de la copie :
les fichiers transférés restent non commités et récupérables avec `workspace
apply`. Les commits faits par l’agent ne sont pas modifiés.

**Limite de la comparaison :** les fichiers déjà présents sur la branche distante
mais absents de la copie filtrée restent préservés, comme auparavant. Une absence
due au filtre ou à une suppression locale n'est pas interprétée comme une
suppression à publier. La branche préparée n'est donc pas une copie exacte du
dossier du poste. Si la sandbox contient des modifications non commitées, la préparation
s'arrête sans les écraser.
L'historique antérieur de la sandbox est conservé dans une branche locale
`<branche-sandbox>-snapshot-backup` : les commits antérieurs restent accessibles
localement, mais ne sont pas ajoutés à l'historique de la branche publiable.
Seul le contenu déjà présent sur la branche distante est accepté. L’origine et
les marqueurs de préparation sont publiés ensemble. Lors d’un lancement sain
sans changement de configuration, le marqueur de contrôle est vérifié avant les
autres mises à jour de la sandbox, même si le token GitHub manque ou que son trousseau
est indisponible. Un changement d’origine approuvée est
refusé avant un redémarrage ; relis et exporte les changements de la sandbox avant
de recréer l'environnement.

**Environnements préparés par une ancienne version :** la présence de l'ancien
marqueur GitHub ne suffit pas à reprendre. Sans le nouveau marqueur de contrôle,
codebox refuse la préparation et conserve les références et les fichiers ; il
ne réécrit pas l'historique pour retirer un éventuel commit d'instantané. Retire
l'accès GitHub avec `codebox bindings revoke github` pour reprendre sans
publication. `codebox workspace apply` récupère les modifications non commitées,
mais ni `apply` ni `export` ne récupèrent les changements déjà commités dans
la sandbox ([suivi de cette limite : #313](https://github.com/etalab-ia/codebox/issues/313)).
Sauvegarde et relis aussi ces commits avant toute recréation. Cette
protection ne retire pas les fichiers qui auraient déjà été pushés sur GitHub.

La préparation ne publie rien automatiquement. Après revue des changements
dans la sandbox, l'agent peut push sa branche puis ouvrir une PR en draft :

```bash
git push -u origin HEAD
gh pr create --draft
```

Pour un token fine-grained, accorde `Contents: read and write` et
`Pull requests: read and write` sur le seul repo concerné ; une organisation
peut aussi exiger son approbation. Le rôle du compte est vérifié à l'initialisation,
mais GitHub applique aussi les permissions propres au token lors du push et de
la création de PR. Le GitHub CLI du poste n'est pas utilisé.

## Révocation

`codebox auth remove` révoque l'accès avant de supprimer l'entrée du trousseau : sur les instances Microsandbox en cours d'exécution, la liaison proxy est supprimée à chaud (la sandbox garde un placeholder inerte jusqu'au prochain redémarrage — un avertissement le signale) ; sur les instances arrêtées, la référence persistée est retirée pour le prochain démarrage. La révocation raisonne par **entrée de stockage**, pas par nom de liaison : un `credentialRef` peut alimenter la liaison Albert depuis une entrée nommée autrement, et c'est la liaison de la sandbox effectivement alimentée qui est retirée (l'instantané le consigne sous la forme `entrée@magasin#liaison`). Supprimer l'entrée d'un stockage ne touche pas les instances liées à l'autre stockage ; une instance dont la clé venait de l'environnement (variable `ALBERT_API_KEY`) est ignorée, cette variable n'appartenant pas à codebox ; une source non confirmable est révoquée puis signalée. Sur agent-vm, la clé est lisible en clair dans la sandbox : la suppression est **refusée** tant qu'une telle instance tourne — y compris lorsque l'entrée supprimée n'est pas nommée `albert` mais alimente la liaison Albert — car retirer la copie du stockage ne révoquerait rien.

## Limites de protection

Ce que codebox garantit, et ce qu'il ne garantit pas.

**Injection par proxy (Microsandbox).** La valeur ne franchit jamais la
frontière : la sandbox ne détient qu'un placeholder. En revanche, **la sandbox
peut utiliser la valeur** vers l'hôte de sa liaison : n'importe quel processus
de la sandbox, y compris l'agent, peut appeler cet hôte et obtenir la
substitution. Empêcher la lecture et autoriser l'usage sont deux choses
différentes : approuver une liaison optionnelle (`codebox bindings approve`)
est précisément ce choix.

**Trousseau.** Les valeurs sont confiées au trousseau natif de la plateforme
(Trousseau, Secret Service, Credential Manager) ; codebox n'ajoute aucun
chiffrement de son côté. Le fichier de repli (`--fallback`) est un fichier JSON
en clair, lisible par le seul propriétaire (`0600`), **non chiffré** : il
demande un consentement explicite et son état est rappelé à chaque affichage.

**Affichage.** Aucune commande codebox n'affiche une valeur : ni `auth status`,
ni `bindings list`, ni `config explain`.
