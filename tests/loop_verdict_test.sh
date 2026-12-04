#!/usr/bin/env bash
# Tests unitaires de verdict() dans scripts/loop.sh, sans dépendance (pas de
# réseau, pas de GitHub) : on extrait la définition de la fonction et on
# l'évalue pour ne pas exécuter le corps de loop.sh.
# Run: bash tests/loop_verdict_test.sh
set -euo pipefail

cd "$(dirname "$0")/.."
eval "$(sed -n '/^verdict()/,/^}/p' scripts/loop.sh)"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# t <attendu> <fichier> : verdict <fichier> doit renvoyer exactement <attendu>.
t() {
  local expected=$1 file=$2 got
  got=$(verdict "$file")
  if [ "$got" != "$expected" ]; then
    echo "ÉCHEC : verdict $file -> attendu «$expected», obtenu «$got»" >&2
    exit 1
  fi
  echo "ok : $file"
}

# 1. une phrase avant le verdict ne masque pas le VERDICT: PASS qui suit.
printf 'Le reviewer a ajouté une remarque avant son verdict.\n\n**VERDICT: PASS**\n' > "$tmp/phrase-puis-pass.md"
t "VERDICT: PASS" "$tmp/phrase-puis-pass.md"

# 2. un verdict entouré d'astérisques est nettoyé.
printf '**VERDICT: FAIL**\n' > "$tmp/verdict-fail.md"
t "VERDICT: FAIL" "$tmp/verdict-fail.md"

# 3. STOP en début de ligne, avec son message.
printf 'STOP: il manque une décision humaine.\n' > "$tmp/stop.md"
t "STOP: il manque une décision humaine." "$tmp/stop.md"

# 4. une citation de « VERDICT: PASS » en plein milieu de ligne ne compte pas.
printf 'Le reviewer a cité « VERDICT: PASS » en plein milieu de sa phrase.\n' > "$tmp/mention.md"
t "" "$tmp/mention.md"

# 5. aucun verdict dans le fichier : sortie vide.
printf 'Rien à signaler ici.\n' > "$tmp/sans-verdict.md"
t "" "$tmp/sans-verdict.md"

echo "verdict : 5 cas OK"
