#!/usr/bin/env bash
# Exécute un ticket dans la boucle d'agents de codebox. Seul ce script parle à
# GitHub (fetch, issue, push, PR, checks) ; les agents n'ont aucun accès
# GitHub (guard.ts) et ne committent jamais : le script commite en
# `git commit -S`, seul un humain fusionne.
#
# Usage : scripts/loop.sh <n>
#
# Reprise : si .loop/<n>/plan.md a été validé, si la branche locale du ticket
# porte déjà le dev, ou si une PR est déjà ouverte pour elle, le script
# reprend automatiquement là où le run précédent s'est arrêté. Une issue
# modifiée depuis le dernier run refait le plan. Pour repartir de zéro :
# supprimer .loop/<n>/ et la branche locale.
#
# Codes de sortie :
#   0  PR verte (checks requis OK)
#   1  pré-vol : arbre sale, outil manquant, issue illisible, push refusé
#   2  un rôle a répondu STOP : seule sa première ligne est affichée
#   3  une porte épuisée (plan : 3 rounds, review : 4 passes, QA : 3 rounds, CI : 3 rounds de fix) ;
#      la branche reste locale
#   4  erreur d'infrastructure après les tentatives de run_agent ; la trace reste dans .loop/<n>/
#   64 usage : <n> manquant ou non numérique
set -euo pipefail

# Tout le corps vit dans main(), appelée en dernière ligne : bash lit ainsi le
# script en entier avant d'exécuter, donc `git switch` (pré-vol, branche) peut
# remplacer scripts/loop.sh sur le disque en pleine course sans le faire
# repartir d'un fichier partiellement lu.
main() {
# Les fonctions et les variables gardent leur portée : tout ce qui n'est pas
# déclaré `local` reste global et est visible par les fonctions appelées.
usage() { echo "usage: scripts/loop.sh <n>" >&2; exit 64; }
N="${1:-}"
[ -n "$N" ] || usage
case "$N" in *[!0-9]*) usage ;; esac
[ -n "${2:-}" ] && usage

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
LOOP="$ROOT/.loop/$N"
mkdir -p "$LOOP"
PI=${PI_BIN:-pi}
command -v "$PI" >/dev/null || { echo "loop: pi est requis" >&2; exit 1; }

say() { printf 'loop: %s\n' "$*" >&2; }
# gh sans GH_TOKEN : un jeton d'environnement viendrait d'un autre compte et
# masquerait le keyring (`gh auth login`).
gh() { command env -u GH_TOKEN gh "$@"; }

# ---------- pré-vol ----------
if git status --porcelain | grep -q .; then echo "loop: l'arbre n'est pas propre, stop" >&2; exit 1; fi
command -v gh >/dev/null || { echo "loop: gh est requis" >&2; exit 1; }
git fetch origin >/dev/null || { echo "loop: git fetch origin a échoué" >&2; exit 1; }
# Le script ne bascule jamais sur main : chaque piste tourne dans son worktree,
# créé une fois avec `git worktree add ../codebox-<piste> --detach origin/main`,
# donc plusieurs boucles peuvent tourner en parallèle.
loop_old_head=$(git rev-parse HEAD)
git switch --detach origin/main >/dev/null
# Re-exécution : main() a lu tout le script en mémoire au lancement, donc si
# origin/main a changé scripts/loop.sh, ce run continuerait sur l'ancienne
# version. On relance sur le script du disque ; LOOP_REEXEC coupe la boucle si
# un second changement survenait pendant la relance. "$@" transmet les
# arguments d'origine (le numéro d'issue).
if [ -z "${LOOP_REEXEC:-}" ] && [ "$(git rev-parse "$loop_old_head:scripts/loop.sh")" != "$(git rev-parse "HEAD:scripts/loop.sh")" ]; then
  say "loop.sh mis à jour, relance sur la nouvelle version"
  LOOP_REEXEC=1 exec "$ROOT/scripts/loop.sh" "$@"
fi
# La loop utilise la même toolchain que la CI (go.mod), pas celle du poste.
export GOTOOLCHAIN="$(sed -n 's/^toolchain //p' apps/codebox/go.mod)"
if [ -z "$GOTOOLCHAIN" ]; then echo "loop: pas de directive toolchain dans apps/codebox/go.mod" >&2; exit 1; fi

# ---------- issue, modèle, branche ----------
json=$(gh issue view "$N" --json title,body) || { echo "loop: impossible de lire l'issue #$N" >&2; exit 1; }
TITLE=$(printf '%s' "$json" | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["title"])')
printf '%s' "$json" | python3 -I -c 'import json,sys; sys.stdout.write(json.load(sys.stdin)["body"])' > "$LOOP/issue.new"
# Issue modifiée depuis le dernier run : un ancien plan validé n'a plus de
# sens, on supprime plan.md et ses relectures pour le refaire. On compare le
# corps (issue.md ne contient que le corps), pas le titre.
if [ -f "$LOOP/issue.md" ] && ! cmp -s "$LOOP/issue.md" "$LOOP/issue.new"; then
  rm -f "$LOOP/plan.md" "$LOOP"/plan-review-r*.md
  say "issue modifiée depuis le dernier run, le plan est refait"
fi
mv "$LOOP/issue.new" "$LOOP/issue.md"
. "$ROOT/scripts/loop-models.env"

# Ligne `**Loop:**` de l'issue : `dev <haiku|deepseek>` (absent = albert/
# deepseek), `security review <yes|no>`. Exemple : `**Loop:** none. Built by
# hand in Pi (albert/deepseek-v4-flash), with Benoit reviewing. Security
# review: yes` → dev absent (deepseek), security yes.
loop_line=$(sed -n -E 's/^.*\*\*Loop:\*\*[[:space:]]*//p' "$LOOP/issue.md" | head -1)
dev_choice=$(printf '%s' "$loop_line" | sed -n -E 's/(^|[^[:alnum:]_])dev[[:space:]]+`?([a-z][a-z0-9-]*)`?.*/\2/p')
sec_choice=$(printf '%s' "$loop_line" | sed -n -E 's/.*[Ss]ecurity[[:space:]]+review[[:space:]]*:?[[:space:]]*`?([a-z]+)`?.*/\1/p')
SECURITY=0
case "$sec_choice" in yes|Yes|YES) SECURITY=1 ;; esac
case "$dev_choice" in
  haiku) MODEL_DEV_USE=$MODEL_DEV_HAIKU ;;
  ""|deepseek) MODEL_DEV_USE=$MODEL_DEV_DEEPSEEK ;;
  *) echo "loop: modèle dev inconnu dans l'issue : $dev_choice" >&2; exit 1 ;;
esac
MODEL_DEV_USE="${MODEL_DEV:-$MODEL_DEV_USE}"
MODEL_FIX_USE="${MODEL_FIX:-$MODEL_DEV_USE}"

# Branche <type>/<n>-<slug> dérivée du titre conventional commit de l'issue.
slug() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]' | sed 's/[^a-z0-9]\{1,\}/-/g; s/^-//; s/-$//'; }
TYPE=$(printf '%s' "$TITLE" | sed -n -E 's/^([a-z][a-z-]*)(\([^)]*\))?:.*/\1/p')
if [ -n "$TYPE" ]; then
  SLUG=$(printf '%s' "$TITLE" | sed -n -E 's/^[a-z][a-z-]*(\([^)]*\))?:[[:space:]]*//p')
else
  TYPE=feat; SLUG="$TITLE"
fi
BRANCH="$TYPE/$N-$(slug "$SLUG")"

# ---------- un appel pi ----------
PIFLAGS=(-p --no-session --no-mcp --no-skills --no-extensions -e "$ROOT/.pi/extensions/guard.ts" --approve)
[ -f "$HOME/.pi/agent/extensions/rtk.ts" ] && PIFLAGS+=(-e "$HOME/.pi/agent/extensions/rtk.ts")

# run_agent <invocation> <sortie> <rôle> <round> <modèle>
# Environnement assaini pour les appels pi : pas de jeton GitHub, pas d'agent
# SSH, git over ssh désactivé, répertoire de config GitHub vide. L'échec se
# lit dans la réponse, jamais dans le code de sortie : `pi -p --mode json`
# sort 0 même quand son dernier message est un 504. Une réponse vide est une
# erreur d'infrastructure. Un modèle `aws/…` a UNE tentative puis son repli
# Albert ($FALLBACK_<RÔLE>) ; un modèle `albert/…` garde 2 tentatives sans
# repli (une panne Albert sort en 4). Jamais de repli sur le même modèle ; un
# repli explicitement vide désactive les 2 tentatives. Un 429 (quota) est
# retenté avec backoff : 3 essais avant de compter l'échec. Toujours en
# échec : sortie 4 avec la cause ; chaque tentative ratée garde son JSON brut
# et une ligne `cause:` dans .loop/<n>/ (gitignoré).
run_agent() {
  local invocation=$1 out=$2 role=$3 round=$4 model=$5
  local attempt tries=2 fb="" used=$model from="" pi_rc=1 usage="" json="" err="" cause=""
  local n429=0 fb_var="FALLBACK_$(printf '%s' "$role" | tr '[:lower:]-' '[:upper:]_')"
  # Garde : on ne lit que les noms d'environnement valides ; les rôles de ce
  # script (plan, plan-review, dev, fix, review, review-security, qa) en
  # produisent toujours un, ce test est une ceinture-bretelles : sans lui,
  # un nom invalide serait lu par eval comme une autre variable parasite.
  if [ "${model#aws/}" != "$model" ] && printf '%s' "$fb_var" | grep -Eq '^[A-Z_][A-Z0-9_]*$'; then
    eval "fb=\${$fb_var:-}"  # les noms de rôles sont fixés par ce script
    if [ -z "$fb" ]; then
      tries=1
    elif [ "$fb" = "$model" ]; then
      fb=""  # jamais de repli sur le même modèle : 2 tentatives sur lui
    fi
  fi
  for attempt in $(seq "$tries"); do
    used=$model; from=""
    if [ "$attempt" -eq 2 ] && [ -n "$fb" ]; then
      used=$fb; from=$model
      say "repli : $role round $round $model -> $fb"
    fi
    json="$LOOP/.raw-$role-r$round-a$attempt.json"
    err="$LOOP/.err-$role-r$round-a$attempt.log"
    while :; do
      set +e
      (
        unset GH_TOKEN GITHUB_TOKEN SSH_AUTH_SOCK
        export GH_CONFIG_DIR=
        export GIT_SSH_COMMAND=false
        exec "$PI" "${PIFLAGS[@]}" --mode json --model "$used" "$invocation"
      ) > "$json" 2> "$err"
      pi_rc=$?
      set -e
      python3 -I "$ROOT/scripts/extract_pi_text.py" < "$json" > "$out" || cause="réponse pi illisible"
      if [ "$pi_rc" -eq 0 ] && [ -s "$out" ]; then
        usage=$(python3 -I "$ROOT/scripts/extract_pi_usage.py" < "$json" || echo "0 0")
        rm -f "$json"
        break 2
      fi
      cause=$(python3 -I "$ROOT/scripts/extract_pi_error.py" < "$json" || echo "erreur illisible")
      [ "$pi_rc" -ne 0 ] && cause="$cause (pi exit $pi_rc)"
      if printf '%s' "$cause" | grep -qiE '429|quota'; then
        n429=$((n429 + 1))
        if [ "$n429" -lt 3 ]; then
          sleep $((n429 * 5))
          say "429 : $role round $round ($used), nouvel essai $n429"
          continue
        fi
      fi
      break
    done
    printf 'cause: %s\n' "$cause" >> "$err"
    say "panne infra : $role round $round ($used) : $cause"
  done
  if [ "$pi_rc" -ne 0 ] || [ ! -s "$out" ]; then
    echo "loop: erreur infra : $role round $round sans réponse utilisable : $cause (trace dans .loop/$N/)" >&2
    exit 4
  fi
  read -r usage_in usage_out <<< "$usage"
  if [ -n "$from" ]; then
    printf '{"role":"%s","model":"%s","round":%s,"input":%s,"output":%s,"fallback_from":"%s"}\n' \
      "$role" "$used" "$round" "$usage_in" "$usage_out" "$from" >> "$LOOP/usage.jsonl"
  else
    printf '{"role":"%s","model":"%s","round":%s,"input":%s,"output":%s}\n' \
      "$role" "$used" "$round" "$usage_in" "$usage_out" >> "$LOOP/usage.jsonl"
  fi
  say "terminé $role round $round ($used)"
}

# verdict <fichier> : première ligne qui, une fois nettoyée (backticks,
# astérisques, soulignés et espaces périphériques retirés), commence par
# "VERDICT: PASS", "VERDICT: FAIL" ou "STOP:". Une ligne qui contient ces
# mots ailleurs qu'en début de ligne ne compte pas ; si aucune ligne de ce
# type n'existe, la sortie est vide (échec en mode fermé, comme avant).
verdict() {
  sed -E 's/^[[:space:]`*_]+//; s/[[:space:]`*_]+$//' "$1" |
    awk '/^(VERDICT: PASS|VERDICT: FAIL|STOP:)/ { print; exit }'
}

# plan_validated <dir> : 0 si le plan existe, est non vide, et que sa dernière
# relecture (le plan-review de plus haut round) a rendu "VERDICT: PASS" ;
# 1 sinon. Renseigne PLAN_REVIEW_V et PLAN_REVIEW_ROUND depuis le fichier
# retenu : le corps de PR s'en sert.
plan_validated() {
  local dir=$1 f r round=0 latest= v
  [ -s "$dir/plan.md" ] || return 1
  for f in "$dir"/plan-review-r*.md; do
    [ -f "$f" ] || continue
    r=${f##*plan-review-r}
    r=${r%.md}
    case $r in *[!0-9]*) continue ;; esac
    if [ "$r" -gt "$round" ]; then round=$r; latest=$f; fi
  done
  [ -n "$latest" ] || return 1
  v=$(verdict "$latest")
  if [ "$v" = "VERDICT: PASS" ]; then
    PLAN_REVIEW_ROUND=$round
    PLAN_REVIEW_V=$v
    return 0
  fi
  return 1
}

# Les relecteurs et la QA lisent .loop/<n>/diff.patch : reconstruit avant chaque
# round et avant la QA pour ne jamais relire le diff d'avant le fix.
refresh_diff() { git diff origin/main...HEAD > "$LOOP/diff.patch"; }

# Le rôle doit rester sur la branche du ticket et y laisser du travail (contrat
# d'agent, pas du contenu) : branche quittée échoue en mode fermé, après
# ré-épinglage de la branche pour un rerun propre. Un rôle qui n'a rien changé
# n'est une erreur que si la branche ne porte encore aucun commit (premier
# round) ; dès qu'elle a au moins un commit au-delà de origin/main, on
# continue. Le script signe.
commit_work() {
  local msg=$1
  if [ "$(git branch --show-current)" != "$BRANCH" ]; then
    git switch "$BRANCH" >/dev/null 2>&1 || git switch -c "$BRANCH" >/dev/null 2>&1
    echo "loop: le rôle a quitté $BRANCH" >&2
    exit 4
  fi
  if git status --porcelain | grep -q .; then
    git add -A
    git commit -S -m "$msg" >/dev/null || { echo "loop: échec du commit signé (signature ou hook)" >&2; exit 4; }
    say "commit signé : $msg"
  elif [ "$(git rev-list --count origin/main..HEAD 2>/dev/null || echo 0)" -gt 0 ]; then
    say "rien à committer, on continue"
    return 0
  else
    echo "loop: le rôle n'a rien changé sur $BRANCH" >&2
    exit 4
  fi
}

# ---------- plan ⇄ plan-review : 3 rounds ----------
# Reprise : un plan validé (plan.md non vide + dernier plan-review PASS)
# saute plan et plan-review ; PLAN_REVIEW_V/ROUND reprennent les valeurs du
# fichier pour le corps de PR.
if plan_validated "$LOOP"; then
  say "reprise : plan déjà validé (round $PLAN_REVIEW_ROUND)"
  touch "$LOOP/usage.jsonl"
else
  rm -f "$LOOP/usage.jsonl"
  say "plan ($MODEL_PLAN)"
  run_agent "/plan $N" "$LOOP/plan.md" plan 0 "$MODEL_PLAN"
  case "$(verdict "$LOOP/plan.md")" in
    STOP:*) printf '%s\n' "$(verdict "$LOOP/plan.md")"; exit 2 ;;
    "VERDICT: PASS") say "plan ok" ;;
    *) echo "loop: le plan n'a donné ni VERDICT ni STOP" >&2; exit 3 ;;
  esac
  PLAN_REVIEW_ROUND=0; PLAN_REVIEW_V=
  for p in 1 2 3; do
    say "plan-review round $p ($MODEL_PLAN_REVIEW)"
    run_agent "/plan-review $N $p" "$LOOP/plan-review-r$p.md" plan-review "$p" "$MODEL_PLAN_REVIEW"
    PLAN_REVIEW_ROUND=$p
    PLAN_REVIEW_V=$(verdict "$LOOP/plan-review-r$p.md")
    case "$PLAN_REVIEW_V" in
      STOP:*) printf '%s\n' "$PLAN_REVIEW_V"; exit 2 ;;
      "VERDICT: PASS") say "plan-review round $p : PASS" ; break ;;
    esac
    if [ "$p" -eq 3 ]; then
      echo "loop: plan toujours refusé après 3 rounds" >&2
      exit 3
    fi
    say "plan-review round $p : FAIL, le plan est revu"
    run_agent "/plan $N $LOOP/plan-review-r$p.md" "$LOOP/plan.md" plan "$p" "$MODEL_PLAN"
    case "$(verdict "$LOOP/plan.md")" in
      STOP:*) printf '%s\n' "$(verdict "$LOOP/plan.md")"; exit 2 ;;
      "VERDICT: PASS") ;;
      *) echo "loop: le plan n'a donné ni VERDICT ni STOP" >&2; exit 3 ;;
    esac
  done
fi

# ---------- branche, dev, commit signé ----------
# Reprise : si la branche locale existe et porte au moins un commit au-delà de
# origin/main, le dev est déjà commité : on reswitch la branche et on reprend
# à la review (review, QA et CI repartent de leur premier round).
if git rev-list --count "origin/main..$BRANCH" >/dev/null 2>&1 &&
   [ "$(git rev-list --count "origin/main..$BRANCH")" -gt 0 ]; then
  git switch "$BRANCH" >/dev/null
  say "reprise : dev déjà commité, on reprend à la review"
else
  if git switch -c "$BRANCH" origin/main >/dev/null 2>&1; then :; else git switch "$BRANCH" >/dev/null; fi
  say "dev ($MODEL_DEV_USE) sur $BRANCH"
  run_agent "/dev $N" "$LOOP/dev.md" dev 0 "$MODEL_DEV_USE"
  case "$(verdict "$LOOP/dev.md")" in
    STOP:*) printf '%s\n' "$(verdict "$LOOP/dev.md")"; exit 2 ;;
  esac
  commit_work "$TITLE"
fi

# ---------- review (+ review-security) ⇄ fix : 4 passes, 3 rounds de fix ----------
rounds=0
REVIEW_V=; REVIEW_SECURITY_V=
for k in 1 2 3 4; do
  rounds=$k
  refresh_diff
  say "review round $k"
  if [ "$SECURITY" -eq 1 ]; then
    run_agent "/review $N $k" "$LOOP/review-r$k.md" review "$k" "$MODEL_REVIEW" & p1=$!
    run_agent "/review-security $N $k" "$LOOP/review-security-r$k.md" review-security "$k" "$MODEL_REVIEW_SECURITY" & p2=$!
    wait "$p1" || exit 4
    wait "$p2" || exit 4
  else
    run_agent "/review $N $k" "$LOOP/review-r$k.md" review "$k" "$MODEL_REVIEW" &
    wait $! || exit 4
  fi
  passed=1; stopped=""
  for role in review review-security; do
    if [ "$role" = review-security ] && { [ "$SECURITY" -eq 0 ] || [ ! -f "$LOOP/$role-r$k.md" ]; }; then
      continue
    fi
    case "$(verdict "$LOOP/$role-r$k.md")" in
      STOP:*) stopped=$(verdict "$LOOP/$role-r$k.md") ;;
      "VERDICT: PASS") ;;
      *) passed=0 ;;
    esac
  done
  if [ -n "$stopped" ]; then printf '%s\n' "$stopped"; exit 2; fi
  if [ "$passed" -eq 1 ]; then
    say "review round $k : PASS"
    REVIEW_V=$(verdict "$LOOP/review-r$k.md")
    [ -f "$LOOP/review-security-r$k.md" ] && REVIEW_SECURITY_V=$(verdict "$LOOP/review-security-r$k.md")
    break
  fi
  say "review round $k : au moins un FAIL"
  if [ "$k" -eq 4 ]; then
    echo "loop: toujours en échec après 4 passes de review" >&2
    exit 3
  fi
  # Fix round k : DeepSeek au round 3 quand le ticket roule sur Haiku.
  fix_model=$MODEL_FIX_USE
  [ "$dev_choice" = haiku ] && [ "$k" -eq 3 ] && fix_model=$MODEL_DEV_DEEPSEEK
  fb="$LOOP/review-r$k.md"
  if [ "$SECURITY" -eq 1 ]; then
    cat "$LOOP/review-r$k.md" "$LOOP/review-security-r$k.md" > "$LOOP/fix-input-r$k.md"
    fb="$LOOP/fix-input-r$k.md"
  fi
  say "fix round $k ($fix_model)"
  run_agent "/dev $N $fb" "$LOOP/fix-r$k.md" fix "$k" "$fix_model"
  case "$(verdict "$LOOP/fix-r$k.md")" in
    STOP:*) printf '%s\n' "$(verdict "$LOOP/fix-r$k.md")"; exit 2 ;;
  esac
  commit_work "fix: review round $k"
done

# ---------- QA ⇄ fix : 3 rounds ----------
for q in 0 1 2 3; do
  if [ "$q" -gt 0 ]; then
    refresh_diff
    say "QA round $q"
  else
    say "QA ($MODEL_QA)"
  fi
  run_agent "/qa $N" "$LOOP/qa.md" qa "$q" "$MODEL_QA"
  qa_v=$(verdict "$LOOP/qa.md")
  case "$qa_v" in
    STOP:*) printf '%s\n' "$qa_v"; exit 2 ;;
  esac
  if [ "$qa_v" = "VERDICT: PASS" ]; then
    say "QA round $q : PASS"
    break
  fi
  if [ "$q" -eq 3 ]; then
    echo "loop: QA toujours en échec après 3 rounds" >&2
    exit 3
  fi
  say "QA round $q : FAIL, fix avec qa.md"
  run_agent "/dev $N $LOOP/qa.md" "$LOOP/fix-qa-r$((q+1)).md" fix "$((q+1))" "$MODEL_FIX_USE"
  case "$(verdict "$LOOP/fix-qa-r$((q+1)).md")" in
    STOP:*) printf '%s\n' "$(verdict "$LOOP/fix-qa-r$((q+1)).md")"; exit 2 ;;
  esac
  commit_work "fix: QA round $((q+1))"
done

# ---------- push, PR ----------
usage_summary() {
  python3 -I - "$LOOP/usage.jsonl" <<'PY'
import json, sys
rows = [json.loads(l) for l in open(sys.argv[1]) if l.strip()]
agg = {}
for r in rows:
    a = agg.setdefault(r["role"], {"i": 0, "o": 0})
    a["i"] += r.get("input") or 0
    a["o"] += r.get("output") or 0
order = ["plan", "plan-review", "dev", "fix", "review", "review-security", "qa"]
for role in order:
    if role in agg:
        print(f"- {role}: {agg[role]['i']} input, {agg[role]['o']} output tokens")
PY
}

say "push $BRANCH"
git push -u origin "$BRANCH" || { echo "loop: push refusé par origin" >&2; exit 1; }
usage_summary > "$LOOP/usage-summary.txt"

# Corps : 2 à 5 phrases du corps de l'issue, `Closes #<n>`, puis un bloc
# <details> (plan, verdicts, QA, tokens) au format CONTRIBUTING.
lead=$(python3 -I - "$LOOP/issue.md" <<'PY'
import re, sys
picked = ""
for p in re.split(r"\n\s*\n+", open(sys.argv[1]).read()):
    s = re.sub(r"^#+\s*", "", " ".join(p.split())).strip()
    if len(s) >= 30:
        picked = " ".join(re.split(r"(?<=[.!?])\s+", s)[:5])
        break
print(picked or "")
PY
)
[ -n "$lead" ] || lead=$TITLE
{
  printf '%s\n\n' "$lead"
  printf 'Closes #%s\n\n' "$N"
  printf '<details>\n<summary>Agent loop evidence</summary>\n\n'
  printf '## Plan\n\n'
  tail -n +2 "$LOOP/plan.md"
  printf '\n## Verdicts\n\n'
  if [ "$PLAN_REVIEW_ROUND" -gt 0 ]; then
    printf -- '- plan-review: %s (round %s)\n' "$PLAN_REVIEW_V" "$PLAN_REVIEW_ROUND"
  fi
  printf -- '- review: %s (round %s)\n' "$REVIEW_V" "$rounds"
  [ -n "$REVIEW_SECURITY_V" ] && printf -- '- review-security: %s (round %s)\n' "$REVIEW_SECURITY_V" "$rounds"
  printf -- '- QA: %s\n' "$qa_v"
  printf '\n## QA\n\n'
  cat "$LOOP/qa.md"
  printf '\n## Token usage\n\n'
  cat "$LOOP/usage-summary.txt"
  printf '\n</details>\n'
} > "$LOOP/pr-body.md"
# Reprise : si une PR ouverte existe déjà pour $BRANCH, on réutilise son
# numéro et son URL au lieu d'un gh pr create qui échouerait ; la branche a
# déjà été poussée ci-dessus.
PR_URL=
PR_NUMBER=
if gh pr view "$BRANCH" --json number,state,url > "$LOOP/pr.json" 2>/dev/null; then
  if [ "$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["state"])' "$LOOP/pr.json")" = OPEN ]; then
    PR_NUMBER=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["number"])' "$LOOP/pr.json")
    PR_URL=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["url"])' "$LOOP/pr.json")
    say "reprise : PR #$PR_NUMBER déjà ouverte"
    # Le corps portait le plan, les verdicts et la QA de l'ancien run : on le
    # remplace par ceux du nouveau (plan, verdicts, QA, tokens). Un échec de
    # cette mise à jour n'arrête pas la loop : la PR reste ouverte.
    gh pr edit "$PR_NUMBER" --body-file "$LOOP/pr-body.md" || say "corps de PR non mis à jour"
  fi
fi
if [ -z "$PR_URL" ]; then
  PR_URL=$(gh pr create --title "$TITLE" --body-file "$LOOP/pr-body.md") || { echo "loop: échec de la création de la PR" >&2; exit 1; }
  PR_NUMBER=$(basename "$PR_URL")
  say "PR créée : $PR_URL"
fi

# ---------- checks requis ----------
# Rouge : d'abord `gh run rerun --failed` une fois (la plupart des échecs CI
# sont des flocons réseau), puis un round de fix avec la queue des logs des
# jobs en échec ; 3 rounds max. ci, gitleaks et osv sont des workflows
# séparés : on prend tous les runs en échec sur le commit de tête. PR derrière
# main : `gh pr update-branch`, jamais de rebase local ; la branche reste à
# jour et les commits signés.
# Runs en échec sur le commit de tête de la PR.
failed_runs() {
  gh run list --branch "$BRANCH" --commit "$(git rev-parse HEAD)" --json databaseId,conclusion \
    -q '.[]|select(.conclusion=="failure").databaseId'
}
ci_round=0
reran=0
nok=0
while :; do
  if [ "$(gh pr view "$PR_NUMBER" --json mergeStateStatus -q .mergeStateStatus 2>/dev/null)" = BEHIND ]; then
    say "la PR est derrière main, mise à jour de la branche"
    gh pr update-branch "$PR_NUMBER" >/dev/null || true
    git fetch origin >/dev/null || true
    git switch "$BRANCH" >/dev/null
    git reset --hard "origin/$BRANCH" >/dev/null || { echo "loop: impossible de caler la branche sur origin/$BRANCH" >&2; exit 1; }
  fi
  if gh pr checks "$PR_NUMBER" --required --watch > "$LOOP/checks.log" 2>&1; then
    say "PR verte"
    break
  fi
  # Juste après la création de la PR ou un push, GitHub peut ne pas encore
  # avoir enregistré les checks : ce n'est ni vert ni rouge. On réessaie
  # toutes les 20 s, 10 fois, avant de traiter la sortie comme rouge.
  if grep -qi 'no checks reported' "$LOOP/checks.log"; then
    nok=$((nok + 1))
    if [ "$nok" -le 10 ]; then
      say "checks pas encore enregistrés (essai $nok/10), nouvel essai dans 20 s"
      sleep 20
      continue
    fi
  fi
  if [ "$reran" -eq 0 ]; then
    reran=1
    runs=$(failed_runs 2>/dev/null || true)
    if [ -n "$runs" ]; then
      for id in $runs; do gh run rerun --failed "$id" >/dev/null || true; done
      say "checks rouges, relance des jobs en échec"
    else
      say "checks rouges, aucun run en échec à relancer"
    fi
    continue
  fi
  reran=0
  ci_round=$((ci_round + 1))
  if [ "$ci_round" -gt 3 ]; then
    echo "loop: CI toujours rouge après 3 rounds de fix" >&2
    exit 3
  fi
  runs=$(failed_runs 2>/dev/null || true)
  if [ -n "$runs" ]; then
    : > "$LOOP/ci-fail-r$ci_round.log"
    for id in $runs; do
      gh run view "$id" --log-failed 2>/dev/null | tail -n 60 >> "$LOOP/ci-fail-r$ci_round.log" || true
    done
  else
    echo "loop: checks rouges mais aucun run en échec sur le commit de tête" >&2
    exit 1
  fi
  say "fix CI round $ci_round ($MODEL_FIX_USE)"
  run_agent "/dev $N $LOOP/ci-fail-r$ci_round.log" "$LOOP/fix-ci-r$ci_round.md" fix "$ci_round" "$MODEL_FIX_USE"
  case "$(verdict "$LOOP/fix-ci-r$ci_round.md")" in
    STOP:*) printf '%s\n' "$(verdict "$LOOP/fix-ci-r$ci_round.md")"; exit 2 ;;
  esac
  commit_work "fix: CI round $ci_round"
  git push >/dev/null || { echo "loop: push refusé par origin" >&2; exit 1; }
  say "push après fix CI round $ci_round"
done

# ---------- fin ----------
# L'arbre reste sur la branche du ticket : le worktree est dédié à la piste.
say "terminé"
[ -f "$LOOP/usage-summary.txt" ] && cat "$LOOP/usage-summary.txt"
return 0
}
main "$@"; exit $?
