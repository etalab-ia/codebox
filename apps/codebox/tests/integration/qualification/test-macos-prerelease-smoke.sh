#!/usr/bin/env bash
# Hermetic CI unit test for macos-prerelease-smoke.sh.
# Validates argument handling, fail-closed platform guards, isolation (zero
# writes to real HOME/MSB_HOME), dry-run report generation, and redaction of
# host paths, usernames, and synthetic secrets on both Linux and macOS.
#
# Note: passing this test validates script logic and safety guards only — NOT
# Apple Silicon Hypervisor.framework / libkrun execution.
set -euo pipefail

SCRIPT_DIR=$(CDPATH='' cd "$(dirname "$0")" && pwd)
TARGET="$SCRIPT_DIR/macos-prerelease-smoke.sh"

TMP=$(mktemp -d "${TMPDIR:-/tmp}/test-macos-smoke.XXXXXX")
trap 'rm -rf "$TMP"' EXIT

checks=0
fail() {
	printf 'not ok - %s\n' "$1" >&2
	exit 1
}

# 1. Syntax check + --help usage output
bash -n "$TARGET" || fail "bash -n syntax check failed"
help_out=$(bash "$TARGET" --help)
grep -Fq "Usage: bash apps/codebox/tests/integration/qualification/macos-prerelease-smoke.sh" <<<"$help_out" || fail "--help missing usage header"
grep -Fq -- "--dry-run" <<<"$help_out" || fail "--help missing --dry-run option"
checks=$((checks + 1))

# 2. Unknown flags and missing --binary path must fail closed (exit 2)
if bash "$TARGET" --unknown-flag >"$TMP/unknown.out" 2>&1; then
	fail "unknown flag unexpectedly succeeded"
fi
grep -Fq "unknown option" "$TMP/unknown.out" || fail "unknown flag did not report unknown option"

if CODEBOX_SMOKE_OS_OVERRIDE=Darwin CODEBOX_SMOKE_ARCH_OVERRIDE=arm64 bash "$TARGET" --dry-run --binary "$TMP/does-not-exist" >"$TMP/badbin.out" 2>&1; then
	fail "missing --binary path unexpectedly succeeded"
fi
grep -Fq -- "--binary" "$TMP/badbin.out" || fail "missing --binary path did not report --binary error"
checks=$((checks + 1))

# 3. Non-macOS / non-arm64 hosts must fail closed without override
if CODEBOX_SMOKE_OS_OVERRIDE=Linux CODEBOX_SMOKE_ARCH_OVERRIDE=x86_64 bash "$TARGET" --dry-run >"$TMP/nonmac.out" 2>&1; then
	fail "non-macOS host unexpectedly succeeded without override"
fi
grep -Fq "Darwin/arm64" "$TMP/nonmac.out" || fail "non-macOS refusal did not name Darwin/arm64"

if CODEBOX_SMOKE_OS_OVERRIDE=Darwin CODEBOX_SMOKE_ARCH_OVERRIDE=x86_64 bash "$TARGET" --dry-run >"$TMP/intel.out" 2>&1; then
	fail "Intel macOS host unexpectedly succeeded"
fi
grep -Fq "Darwin/arm64" "$TMP/intel.out" || fail "Intel macOS refusal did not name Darwin/arm64"
checks=$((checks + 1))

# 4. Missing Hypervisor.framework on real (non-dry-run) macOS arm64 must fail closed
if CODEBOX_SMOKE_OS_OVERRIDE=Darwin CODEBOX_SMOKE_ARCH_OVERRIDE=arm64 CODEBOX_SMOKE_HV_PATH="$TMP/no-hv" bash "$TARGET" >"$TMP/nohv.out" 2>&1; then
	fail "missing Hypervisor.framework unexpectedly succeeded"
fi
grep -Fq "Hypervisor.framework" "$TMP/nohv.out" || fail "missing Hypervisor.framework did not explain cause"
checks=$((checks + 1))

# 5. Dry-run with isolated fake HOME + fake candidate binary: verifies zero
# host mutation, report file output, and redaction of real HOME, username,
# temp paths, and synthetic secret values.
fake_home="$TMP/secret-home-alice"
fake_msb="$TMP/secret-msb-home"
mkdir -p "$fake_home" "$fake_msb"

fake_bin="$TMP/fake-codebox"
cat > "$fake_bin" <<EOF
#!/bin/sh
if [ "\${1:-}" = "version" ]; then
  printf 'codebox 0.99.0 home=%s path=/Users/alice-dev/work key=synthetic-macos-smoke-albert-key-not-a-secret canary=host-canary-not-a-secret\n' "$fake_home"
  exit 0
fi
exit 0
EOF
chmod +x "$fake_bin"

report_file="$TMP/report.md"
HOME="$fake_home" \
USER="alice-dev" \
MSB_HOME="$fake_msb" \
CODEBOX_SMOKE_ALLOW_NON_MACOS=1 \
	bash "$TARGET" --dry-run --binary "$fake_bin" --report "$report_file"

test -s "$report_file" || fail "dry-run did not write report file"
grep -Fq "DRY-RUN (no microVM executed)" "$report_file" || fail "dry-run verdict missing from report"
grep -Fq "| S1 |" "$report_file" || fail "report missing S1 row"
grep -Fq "| S5 |" "$report_file" || fail "report missing S5 row"
grep -Fq "<HOST_HOME>" "$report_file" || fail "report did not redact HOST_HOME"
grep -Fq "/<USER>/" "$report_file" || fail "report did not redact username path segment"
grep -Fq "<REDACTED_SYNTHETIC_KEY>" "$report_file" || fail "report did not redact synthetic key"
grep -Fq "<REDACTED_CANARY>" "$report_file" || fail "report did not redact canary"

for leaked in "$fake_home" "alice-dev" "synthetic-macos-smoke-albert-key-not-a-secret" "host-canary-not-a-secret"; do
	if grep -Fq "$leaked" "$report_file"; then
		fail "report leaked sensitive value: $leaked"
	fi
done

# Host HOME and MSB_HOME must remain completely untouched.
if [ -n "$(ls -A "$fake_home")" ]; then
	fail "dry-run mutated real HOME directory"
fi
if [ -n "$(ls -A "$fake_msb")" ]; then
	fail "dry-run mutated real MSB_HOME directory"
fi
checks=$((checks + 1))

# 6. --skip-installer and --with-guest-agents flags are reflected accurately in report
flag_report="$TMP/flags-report.md"
HOME="$fake_home" \
USER="alice-dev" \
MSB_HOME="$fake_msb" \
CODEBOX_SMOKE_ALLOW_NON_MACOS=1 \
	bash "$TARGET" --dry-run --skip-installer --with-guest-agents --binary "$fake_bin" --report "$flag_report"
grep -Fq "| S2 | Piped install.sh + macOS kqueue PTY | **SKIP** |" "$flag_report" || fail "--skip-installer did not mark S2 SKIP"
grep -Fq "| S6 | Live candidate CLI start + guest-prep + export + restart (--with-guest-agents) | **DRY-RUN** |" "$flag_report" || fail "--with-guest-agents did not mark S6 DRY-RUN"
checks=$((checks + 1))

printf 'ok - %d macOS pre-release smoke runner checks passed\n' "$checks"
