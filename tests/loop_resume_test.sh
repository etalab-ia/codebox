#!/usr/bin/env bash
# Tests unitaires de plan_validated() dans scripts/loop.sh, sans dépendance
# (pas de réseau, pas de GitHub) : on extrait la définition des fonctions
# verdict() et plan_validated() et on les évalue pour ne pas exécuter le
# corps de loop.sh.
# Run: bash tests/loop_resume_test.sh
set -euo pipefail

cd "$(dirname "$0")/.."
eval "$(sed -n '/^verdict()/,/^}/p' scripts/loop.sh)"
eval "$(sed -n '/^plan_validated()/,/^}/p' scripts/loop.sh)"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# 1. plan.md présent et dernière relecture PASS : plan_validated rend 0 et
#    mémorise le round et le verdict pour le corps de PR.
mkdir "$tmp/ok"
printf 'Plan validé au premier round.\n\n**VERDICT: PASS**\n' > "$tmp/ok/plan.md"
printf '**VERDICT: PASS**\n' > "$tmp/ok/plan-review-r1.md"
if plan_validated "$tmp/ok"; then rc=0; else rc=1; fi
if [ "$rc" -ne 0 ]; then
  echo "ÉCHEC : plan présent et relecture PASS -> attendu 0, obtenu $rc" >&2
  exit 1
fi
if [ "$PLAN_REVIEW_ROUND" != 1 ] || [ "$PLAN_REVIEW_V" != "VERDICT: PASS" ]; then
  echo "ÉCHEC : plan_validated doit renseigner PLAN_REVIEW_ROUND=1 et PLAN_REVIEW_V=VERDICT: PASS" >&2
  exit 1
fi
echo "ok : plan présent, dernière relecture PASS"

# 2. dernière relecture FAIL alors qu'une précédente était PASS : 1.
mkdir "$tmp/fail-apres-pass"
printf 'Plan.\n' > "$tmp/fail-apres-pass/plan.md"
printf '**VERDICT: PASS**\n' > "$tmp/fail-apres-pass/plan-review-r1.md"
printf '**VERDICT: FAIL**\n' > "$tmp/fail-apres-pass/plan-review-r2.md"
if plan_validated "$tmp/fail-apres-pass"; then rc=0; else rc=1; fi
if [ "$rc" -ne 1 ]; then
  echo "ÉCHEC : dernière relecture FAIL -> attendu 1, obtenu $rc" >&2
  exit 1
fi
echo "ok : dernière relecture FAIL après un PASS"

# 3. pas de plan.md : 1.
mkdir "$tmp/sans-plan"
if plan_validated "$tmp/sans-plan"; then rc=0; else rc=1; fi
if [ "$rc" -ne 1 ]; then
  echo "ÉCHEC : sans plan.md -> attendu 1, obtenu $rc" >&2
  exit 1
fi
echo "ok : pas de plan.md"

echo "plan_validated : 3 cas OK"
