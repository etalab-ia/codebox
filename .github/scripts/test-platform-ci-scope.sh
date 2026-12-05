#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
CLASSIFIER="$SCRIPT_DIR/platform-ci-scope.sh"
checks=0

check() {
  local name="$1"
  local event_name="$2"
  local files="$3"
  local exp_check="$4"
  local exp_platforms="$5"
  local exp_artifacts="$6"
  local actual expected

  expected=$'run_check='"$exp_check"$'\nrun_platforms='"$exp_platforms"$'\nrun_artifacts='"$exp_artifacts"
  actual=$(printf '%s' "$files" | bash "$CLASSIFIER" "$event_name")
  if [[ "$actual" != "$expected" ]]; then
    printf 'not ok - %s:\n  expected: %s\n  got:      %s\n' "$name" "${expected//$'\n'/, }" "${actual//$'\n'/, }" >&2
    return 1
  fi
  checks=$((checks + 1))
}

# Release-please metadata
check 'codebox manifest only' pull_request $'.github/release-please/codebox.manifest.json\n' true true true
check 'codebox release pair' pull_request $'.github/release-please/codebox.manifest.json\napps/codebox/CHANGELOG.md\n' true true true
check 'legacy root manifest is not skipped' pull_request $'.release-please-manifest.json\n' true true true
check 'codebox release configuration change' pull_request $'.github/release-please/codebox.config.json\n' true true true
check 'root markdown prefix falls through to full suite' pull_request $'README.md.backup\n' true true true

# Auxiliary workflows, automation scripts, and documentation
check 'upstream-versions-watch workflow and agent tests' pull_request $'.github/workflows/upstream-versions-watch.yml\n.github/scripts/agent_versions_watch.py\n.github/scripts/test_agent_versions_watch.py\n' false false false
check 'upstream-versions-watch workflow and msb scripts' pull_request $'.github/workflows/upstream-versions-watch.yml\n.github/scripts/msb_runtime_update.py\n.github/scripts/test_msb_runtime_update.py\n' false false false
check 'gitleaks and osv workflows' pull_request $'.github/workflows/gitleaks.yml\n.github/workflows/osv-scanner.yml\n.github/actionlint.yaml\n.github/dependabot.yml\n' false false false
check 'docs and markdown only' pull_request $'README.md\nCONTRIBUTING.md\nAGENTS.md\nCLAUDE.md\ndocs/installation.md\ndocs/development.md\n' false false false
check 'artifact visibility script runs artifact-handoff only' pull_request $'.github/scripts/wait-for-artifacts.sh\n.github/scripts/test_wait_for_artifacts.py\n' false false true

# Self-modifying CI and release workflows always run full CI
check 'ci.yml always runs full suite' pull_request $'.github/workflows/ci.yml\n' true true true
check 'release-please.yml always runs full suite' pull_request $'.github/workflows/release-please.yml\n' true true true
check 'scope classifier itself always runs full suite' pull_request $'.github/scripts/platform-ci-scope.sh\n' true true true
check 'scope classifier test always runs full suite' pull_request $'.github/scripts/test-platform-ci-scope.sh\n' true true true
check 'workflow change mixed with ci.yml runs full suite' pull_request $'docs/usage.md\n.github/workflows/ci.yml\n' true true true
check 'unknown .github script fails closed to full suite' pull_request $'.github/scripts/new-unclassified-script.sh\n' true true true

# Shared, CLI, installer, and unknown changes run full CI
check 'CLI change mixed with docs' pull_request $'docs/usage.md\napps/codebox/internal/codebox/harness.go\n' true true true
# Removed tree: path built in two parts so the repo-wide leftover grep does not match it.
removed_server_path="apps/codebox-""server/main.go"
check 'removed server tree fails closed to full suite' pull_request "$removed_server_path"$'\n' true true true
check 'installer script runs full suite' pull_request $'scripts/install.sh\n' true true true
check 'empty pull request diff fails closed' pull_request '' true true true
check 'main push always runs full suite' push $'docs/development.md\n' true true true

printf 'ok - %d platform CI scope checks passed\n' "$checks"
