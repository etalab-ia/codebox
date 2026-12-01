#!/usr/bin/env bash
# One-command, isolated pre-release smoke runner for Apple Silicon macOS.
#
# GitHub-hosted macos-15 runners do not expose Hypervisor.framework nested
# virtualization, so real libkrun microVM + macOS kqueue + PTY attach checks
# must execute on real Apple Silicon hardware before merging a CLI release PR.
#
# Everything runs inside a disposable temp directory with isolated HOME, XDG_*,
# MSB_HOME, sealed Keychain stub, and synthetic canary values so the host's
# real configuration, Keychain, and sandboxes are never touched.
set -euo pipefail

SCRIPT_DIR=$(CDPATH='' cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd "$SCRIPT_DIR/../../../../.." && pwd)
APPS_CODEBOX="$REPO_ROOT/apps/codebox"

BINARY_ARG=""
REPORT_PATH=""
DRY_RUN=0
WITH_GUEST_AGENTS=0
SKIP_INSTALLER=0

usage() {
	cat <<'EOF'
Usage: bash apps/codebox/tests/integration/qualification/macos-prerelease-smoke.sh [options]

Runs an isolated, non-destructive pre-release smoke sequence on Apple Silicon macOS:
  S1  Candidate binary inventory (version, commit SHA, macOS version, arch)
  S2  Piped scripts/install.sh (curl | sh) + real macOS kqueue PTY verification (#560)
  S3  Real-binary PTY user-journey suite (apps/codebox/tests/e2e, when present)
  S4  Read-only doctor guard + isolated project init + synthetic .env isolation
  S5  Real libkrun microVM boot, sealed workspace .env exclusion, AttachInteractive
      PTY roundtrip, and stop/restart persistence (TestMSBHardwareQualification)
  S6  Optional (--with-guest-agents): real microVM OpenCode/Pi guest-prep probe

Options:
  --binary PATH        Use an existing candidate codebox binary instead of building ./cmd/codebox
  --report PATH        Write the redacted Markdown summary report to PATH (default: stdout)
  --with-guest-agents  Also check live guest agent readiness (requires network)
  --skip-installer     Skip S2 POSIX installer check
  --dry-run            Verify prerequisites, isolation layout, and report redaction without booting a VM
  --help               Show this help and exit
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--binary)
			[ "$#" -ge 2 ] || { printf 'error: --binary requires a path\n' >&2; exit 2; }
			BINARY_ARG=$2
			shift 2
			;;
		--report)
			[ "$#" -ge 2 ] || { printf 'error: --report requires a path\n' >&2; exit 2; }
			REPORT_PATH=$2
			shift 2
			;;
		--with-guest-agents)
			WITH_GUEST_AGENTS=1
			shift
			;;
		--skip-installer)
			SKIP_INSTALLER=1
			shift
			;;
		--dry-run)
			DRY_RUN=1
			shift
			;;
		--help|-h)
			usage
			exit 0
			;;
		*)
			printf 'error: unknown option: %s\n' "$1" >&2
			usage >&2
			exit 2
			;;
	esac
done

ORIGINAL_HOME="${HOME:-}"
ORIGINAL_USER="${USER:-$(id -un 2>/dev/null || echo unknown)}"
HOST_OS="${CODEBOX_SMOKE_OS_OVERRIDE:-$(uname -s)}"
HOST_ARCH="${CODEBOX_SMOKE_ARCH_OVERRIDE:-$(uname -m)}"
HV_FRAMEWORK="${CODEBOX_SMOKE_HV_PATH:-/System/Library/Frameworks/Hypervisor.framework}"

if [ "$HOST_OS" != "Darwin" ] || [ "$HOST_ARCH" != "arm64" ]; then
	if [ "$DRY_RUN" -eq 1 ] && [ "${CODEBOX_SMOKE_ALLOW_NON_MACOS:-0}" = "1" ]; then
		:
	else
		printf 'error: macOS Apple Silicon (Darwin/arm64) is required; detected %s/%s\n' "$HOST_OS" "$HOST_ARCH" >&2
		exit 2
	fi
fi

if [ "$DRY_RUN" -eq 0 ] && [ ! -e "$HV_FRAMEWORK" ]; then
	printf 'error: Hypervisor.framework not found at %s\n' "$HV_FRAMEWORK" >&2
	exit 2
fi

if [ -n "$BINARY_ARG" ]; then
	if [ ! -f "$BINARY_ARG" ] || [ ! -x "$BINARY_ARG" ]; then
		printf 'error: --binary must point to an executable file: %s\n' "$BINARY_ARG" >&2
		exit 2
	fi
	BINARY_ARG=$(CDPATH='' cd "$(dirname "$BINARY_ARG")" && printf '%s/%s' "$(pwd)" "$(basename "$BINARY_ARG")")
fi

WORK_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/codebox-macos-smoke.XXXXXX")
RESULTS_FILE="$WORK_ROOT/results.tsv"
LOG_DIR="$WORK_ROOT/logs"
mkdir -p "$LOG_DIR"
: > "$RESULTS_FILE"

SYNTHETIC_KEY="synthetic-macos-smoke-albert-key-not-a-secret"
SYNTHETIC_DOTENV_CANARY="host-canary-not-a-secret"

cleanup() {
	status=$?
	if [ -d "$WORK_ROOT" ]; then
		# Best-effort teardown of any disposable sandbox inside isolated MSB_HOME.
		if [ -n "${CANDIDATE_BIN:-}" ] && [ -x "${CANDIDATE_BIN:-}" ] && [ -d "$WORK_ROOT/project" ] && [ -n "${SMOKE_PATH:-}" ]; then
			(
				cd "$WORK_ROOT/project"
				run_isolated "$CANDIDATE_BIN" clean --microsandbox >/dev/null 2>&1 || true
			)
		fi
		rm -rf "$WORK_ROOT"
	fi
	exit "$status"
}
trap cleanup EXIT

# Prepare completely isolated host environment.
SMOKE_HOME="$WORK_ROOT/home"
SMOKE_MSB_HOME="$WORK_ROOT/msb-home"
SEALED_BIN="$WORK_ROOT/sealed-bin"
mkdir -p \
	"$SMOKE_HOME/.config" \
	"$SMOKE_HOME/.local/bin" \
	"$SMOKE_HOME/.local/share" \
	"$SMOKE_HOME/.local/state" \
	"$SMOKE_HOME/.cache" \
	"$SMOKE_MSB_HOME" \
	"$SEALED_BIN"

cat > "$SMOKE_HOME/.gitconfig" <<'EOF'
[user]
	name = Codebox Pre-Release Smoke
	email = smoke@example.gouv.fr
[init]
	defaultBranch = main
EOF

# Seal native macOS Keychain CLI so smoke runs never touch the maintainer's
# real login Keychain or block on GUI authorization prompts.
cat > "$SEALED_BIN/security" <<'EOF'
#!/bin/sh
printf 'security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.\n' >&2
exit 44
EOF
chmod +x "$SEALED_BIN/security"

SMOKE_PATH="$SEALED_BIN:$SMOKE_HOME/.local/bin:${PATH:-/usr/local/bin:/usr/bin:/bin}"

record_result() {
	step_id=$1
	step_name=$2
	step_status=$3
	step_detail=$4
	printf '%s\t%s\t%s\t%s\n' "$step_id" "$step_name" "$step_status" "$step_detail" >> "$RESULTS_FILE"
}

# Literal (non-regex) redaction of sensitive host paths, username, and synthetic keys.
redact_text() {
	awk \
		-v work_root="$WORK_ROOT" \
		-v orig_home="$ORIGINAL_HOME" \
		-v orig_user="$ORIGINAL_USER" \
		-v syn_key="$SYNTHETIC_KEY" \
		-v syn_canary="$SYNTHETIC_DOTENV_CANARY" \
		'
		function replace_all(str, needle, repl,    idx, out) {
			if (needle == "") return str
			out = ""
			while ((idx = index(str, needle)) > 0) {
				out = out substr(str, 1, idx - 1) repl
				str = substr(str, idx + length(needle))
			}
			return out str
		}
		{
			line = $0
			line = replace_all(line, work_root, "<SMOKE_TMP>")
			if (orig_home != "" && orig_home != "/") {
				line = replace_all(line, orig_home, "<HOST_HOME>")
			}
			line = replace_all(line, syn_key, "<REDACTED_SYNTHETIC_KEY>")
			line = replace_all(line, syn_canary, "<REDACTED_CANARY>")
			if (orig_user != "" && orig_user != "root" && orig_user != "unknown") {
				line = replace_all(line, "/" orig_user "/", "/<USER>/")
			}
			print line
		}
		'
}

run_isolated() {
	env -i \
		HOME="$SMOKE_HOME" \
		USER="codebox-smoke" \
		LOGNAME="codebox-smoke" \
		PATH="$SMOKE_PATH" \
		SHELL="/bin/zsh" \
		TERM="${TERM:-xterm-256color}" \
		LANG="C.UTF-8" \
		XDG_CONFIG_HOME="$SMOKE_HOME/.config" \
		XDG_DATA_HOME="$SMOKE_HOME/.local/share" \
		XDG_STATE_HOME="$SMOKE_HOME/.local/state" \
		XDG_CACHE_HOME="$SMOKE_HOME/.cache" \
		MSB_HOME="$SMOKE_MSB_HOME" \
		MSB_BACKEND="local" \
		GIT_CONFIG_GLOBAL="$SMOKE_HOME/.gitconfig" \
		GIT_CONFIG_NOSYSTEM="1" \
		"$@"
}

GIT_SHA=$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo "unknown")
OS_VERSION="$HOST_OS"
if [ "$HOST_OS" = "Darwin" ] && command -v sw_vers >/dev/null 2>&1; then
	OS_VERSION="macOS $(sw_vers -productVersion) ($(sw_vers -buildVersion))"
fi

CANDIDATE_BIN=""
CANDIDATE_VERSION="unknown"
FAILURES=0

# --- S1: Candidate binary & inventory ---
if [ "$DRY_RUN" -eq 1 ]; then
	if [ -n "$BINARY_ARG" ]; then
		CANDIDATE_BIN=$BINARY_ARG
		CANDIDATE_VERSION=$(run_isolated "$CANDIDATE_BIN" version 2>&1 | tr '\n' ' ' | sed 's/  */ /g' || echo "unavailable")
		record_result "S1" "Candidate binary inventory" "DRY-RUN" "Using provided binary ($CANDIDATE_VERSION)"
	else
		record_result "S1" "Candidate binary inventory" "DRY-RUN" "Would compile ./cmd/codebox into isolated temp dir"
	fi
else
	if [ -n "$BINARY_ARG" ]; then
		CANDIDATE_BIN=$BINARY_ARG
	else
		CANDIDATE_BIN="$WORK_ROOT/codebox"
		if ! (cd "$APPS_CODEBOX" && CGO_ENABLED=1 go build -o "$CANDIDATE_BIN" ./cmd/codebox) >"$LOG_DIR/s1-build.log" 2>&1; then
			record_result "S1" "Candidate binary inventory" "FAIL" "go build ./cmd/codebox failed"
			FAILURES=$((FAILURES + 1))
		fi
	fi
	if [ "$FAILURES" -eq 0 ]; then
		CANDIDATE_VERSION=$(run_isolated "$CANDIDATE_BIN" version 2>&1 | tr '\n' ' ' | sed 's/  */ /g' || echo "unavailable")
		record_result "S1" "Candidate binary inventory" "PASS" "$CANDIDATE_VERSION"
	fi
fi

run_go_isolated() {
	go_cache=$(go env GOCACHE 2>/dev/null || true)
	go_modcache=$(go env GOMODCACHE 2>/dev/null || true)
	go_path=$(go env GOPATH 2>/dev/null || true)
	(
		export HOME="$SMOKE_HOME"
		export XDG_CONFIG_HOME="$SMOKE_HOME/.config"
		export XDG_DATA_HOME="$SMOKE_HOME/.local/share"
		export XDG_STATE_HOME="$SMOKE_HOME/.local/state"
		export XDG_CACHE_HOME="$SMOKE_HOME/.cache"
		export PATH="$SMOKE_PATH"
		[ -n "$go_cache" ] && export GOCACHE="$go_cache"
		[ -n "$go_modcache" ] && export GOMODCACHE="$go_modcache"
		[ -n "$go_path" ] && export GOPATH="$go_path"
		unset MSB_PATH MSB_LIBKRUNFW_PATH
		"$@"
	)
}

# --- S2: Piped scripts/install.sh + macOS kqueue PTY verification ---
if [ "$SKIP_INSTALLER" -eq 1 ]; then
	record_result "S2" "Piped install.sh + macOS kqueue PTY" "SKIP" "Skipped via --skip-installer"
elif [ "$DRY_RUN" -eq 1 ]; then
	record_result "S2" "Piped install.sh + macOS kqueue PTY" "DRY-RUN" "Would run sh apps/codebox/tests/installers/test-posix.sh"
else
	if (
		export PATH="$SMOKE_PATH"
		sh "$APPS_CODEBOX/tests/installers/test-posix.sh"
	) >"$LOG_DIR/s2-installer.log" 2>&1; then
		record_result "S2" "Piped install.sh + macOS kqueue PTY" "PASS" "test-posix.sh passed including macOS kqueue check on fd 0"
	else
		record_result "S2" "Piped install.sh + macOS kqueue PTY" "FAIL" "test-posix.sh failed (see redacted tail)"
		FAILURES=$((FAILURES + 1))
	fi
fi

# --- S3: Real-binary PTY user journeys (apps/codebox/tests/e2e) ---
if [ "$DRY_RUN" -eq 1 ]; then
	if [ -d "$APPS_CODEBOX/tests/e2e" ]; then
		record_result "S3" "Real-binary PTY user journeys" "DRY-RUN" "Would run go -C apps/codebox test -v -count=1 ./tests/e2e"
	else
		record_result "S3" "Real-binary PTY user journeys" "DRY-RUN" "apps/codebox/tests/e2e not present in this checkout (would skip)"
	fi
elif [ ! -d "$APPS_CODEBOX/tests/e2e" ] || ! command -v go >/dev/null 2>&1; then
	record_result "S3" "Real-binary PTY user journeys" "SKIP" "Go toolchain or apps/codebox/tests/e2e unavailable"
else
	if run_go_isolated go -C "$APPS_CODEBOX" test -v -count=1 ./tests/e2e >"$LOG_DIR/s3-e2e-pty.log" 2>&1; then
		record_result "S3" "Real-binary PTY user journeys" "PASS" "go test ./tests/e2e passed on macOS"
	else
		record_result "S3" "Real-binary PTY user journeys" "FAIL" "go test ./tests/e2e failed"
		FAILURES=$((FAILURES + 1))
	fi
fi

# --- S4: Read-only doctor guard + isolated init + .env canary isolation ---
if [ "$DRY_RUN" -eq 1 ]; then
	record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "DRY-RUN" "Would verify doctor leaves empty MSB_HOME untouched, init writes manifest, and .env is never loaded"
elif [ -z "$CANDIDATE_BIN" ] || [ ! -x "$CANDIDATE_BIN" ]; then
	record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "SKIP" "No candidate binary available"
else
	SMOKE_PROJECT="$WORK_ROOT/project"
	mkdir -p "$SMOKE_PROJECT"
	(
		cd "$SMOKE_PROJECT"
		run_isolated git init -q
		printf 'smoke-readme\n' > README.md
		printf 'ALBERT_API_KEY=%s\nRUNTIME=dotenv-invalid-runtime\n' "$SYNTHETIC_DOTENV_CANARY" > .env
		chmod 600 .env
		run_isolated git add README.md
		run_isolated git commit -q -m "init"
	)

	s4_ok=1
	# 1. doctor --microsandbox on empty MSB_HOME must fail without creating files.
	if (cd "$SMOKE_PROJECT" && run_isolated "$CANDIDATE_BIN" doctor --microsandbox) >"$LOG_DIR/s4-doctor.log" 2>&1; then
		s4_ok=0
		record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "FAIL" "doctor --microsandbox unexpectedly succeeded on empty MSB_HOME"
		FAILURES=$((FAILURES + 1))
	elif [ -n "$(ls -A "$SMOKE_MSB_HOME" 2>/dev/null || true)" ]; then
		s4_ok=0
		record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "FAIL" "doctor --microsandbox mutated empty MSB_HOME"
		FAILURES=$((FAILURES + 1))
	fi

	# 2. Seed synthetic fallback key + init --yes + verify .env is ignored.
	if [ "$s4_ok" -eq 1 ]; then
		if ! printf '%s\n' "$SYNTHETIC_KEY" | (cd "$SMOKE_PROJECT" && run_isolated "$CANDIDATE_BIN" auth add albert --stdin --fallback) >"$LOG_DIR/s4-auth.log" 2>&1; then
			s4_ok=0
			record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "FAIL" "auth add --stdin --fallback failed"
			FAILURES=$((FAILURES + 1))
		fi
	fi
	if [ "$s4_ok" -eq 1 ]; then
		if ! (cd "$SMOKE_PROJECT" && run_isolated "$CANDIDATE_BIN" init --root "$SMOKE_PROJECT" --runtime microsandbox --isolation full --yes) >"$LOG_DIR/s4-init.log" 2>&1; then
			s4_ok=0
			record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "FAIL" "codebox init --yes failed"
			FAILURES=$((FAILURES + 1))
		fi
	fi
	if [ "$s4_ok" -eq 1 ]; then
		if grep -Fq "$SYNTHETIC_DOTENV_CANARY" "$LOG_DIR/s4-doctor.log" "$LOG_DIR/s4-init.log" 2>/dev/null || grep -Fq "RUNTIME doit valoir" "$LOG_DIR/s4-doctor.log" 2>/dev/null; then
			s4_ok=0
			record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "FAIL" ".env canary leaked or was loaded"
			FAILURES=$((FAILURES + 1))
		fi
	fi
	if [ "$s4_ok" -eq 1 ]; then
		record_result "S4" "Doctor read-only guard + isolated init + .env isolation" "PASS" "doctor read-only on empty MSB_HOME, manifest created, .env ignored"
	fi
fi

# --- S5: Real Apple Silicon libkrun microVM boot, sealed workspace, PTY attach, restart ---
if [ "$DRY_RUN" -eq 1 ]; then
	record_result "S5" "Real libkrun microVM + sealed workspace + PTY attach + restart" "DRY-RUN" "Would run CODEBOX_MSB_HARDWARE_QUALIFICATION=1 TestMSBHardwareQualification on Hypervisor.framework"
elif ! command -v go >/dev/null 2>&1; then
	record_result "S5" "Real libkrun microVM + sealed workspace + PTY attach + restart" "SKIP" "Go toolchain unavailable (run from repo checkout with Go to execute TestMSBHardwareQualification)"
else
	if (
		export CODEBOX_MSB_HARDWARE_QUALIFICATION=1
		export MSB_BACKEND=local
		run_go_isolated go -C "$APPS_CODEBOX" test ./internal/codebox -run '^TestMSBHardwareQualification$' -count=1 -v -timeout=9m
	) >"$LOG_DIR/s5-libkrun.log" 2>&1; then
		record_result "S5" "Real libkrun microVM + sealed workspace + PTY attach + restart" "PASS" "Managed runtime, libkrun boot, .env exclusion, AttachInteractive PTY, and restart persistence passed"
	else
		record_result "S5" "Real libkrun microVM + sealed workspace + PTY attach + restart" "FAIL" "TestMSBHardwareQualification failed (inspect logs)"
		FAILURES=$((FAILURES + 1))
	fi
fi

# --- S6: Optional live candidate CLI guest-prep, workspace export, restart, clean ---
if [ "$WITH_GUEST_AGENTS" -eq 0 ]; then
	record_result "S6" "Live candidate CLI start + guest-prep + export + restart (--with-guest-agents)" "SKIP" "Opt-in via --with-guest-agents"
elif [ "$DRY_RUN" -eq 1 ]; then
	record_result "S6" "Live candidate CLI start + guest-prep + export + restart (--with-guest-agents)" "DRY-RUN" "Would run candidate codebox start/workspace/stop/restart/clean --microsandbox in isolated project"
elif [ -z "$CANDIDATE_BIN" ] || [ ! -x "$CANDIDATE_BIN" ] || [ ! -d "${SMOKE_PROJECT:-}" ]; then
	record_result "S6" "Live candidate CLI start + guest-prep + export + restart (--with-guest-agents)" "SKIP" "Isolated candidate binary or project unavailable"
else
	if (
		cd "$SMOKE_PROJECT"
		run_isolated "$CANDIDATE_BIN" start --microsandbox
		run_isolated "$CANDIDATE_BIN" workspace status --microsandbox
		run_isolated "$CANDIDATE_BIN" stop --microsandbox
		run_isolated "$CANDIDATE_BIN" restart --microsandbox
		run_isolated "$CANDIDATE_BIN" workspace export --microsandbox --out "$WORK_ROOT/smoke-export.patch"
		run_isolated "$CANDIDATE_BIN" clean --microsandbox
	) >"$LOG_DIR/s6-guest-agents.log" 2>&1; then
		record_result "S6" "Live candidate CLI start + guest-prep + export + restart (--with-guest-agents)" "PASS" "Candidate CLI start, guest-prep, workspace status/export, stop/restart, and clean passed"
	else
		record_result "S6" "Live candidate CLI start + guest-prep + export + restart (--with-guest-agents)" "FAIL" "Candidate CLI microsandbox lifecycle failed (inspect logs)"
		FAILURES=$((FAILURES + 1))
	fi
fi

VERDICT="GO"
if [ "$DRY_RUN" -eq 1 ]; then
	VERDICT="DRY-RUN (no microVM executed)"
elif [ "$FAILURES" -gt 0 ]; then
	VERDICT="NO-GO ($FAILURES failed step(s))"
fi

generate_report() {
	cat <<EOF
### macOS Apple Silicon Pre-Release Smoke Report

- **Commit:** \`$GIT_SHA\`
- **Host:** $OS_VERSION (\`$HOST_OS/$HOST_ARCH\`)
- **Candidate:** $CANDIDATE_VERSION
- **Isolation:** Temp \`HOME\` + \`MSB_HOME\` + sealed Keychain stub (host config untouched)
- **Verdict:** **$VERDICT**

| Step | Check | Result | Detail |
| --- | --- | --- | --- |
EOF
	while IFS="$(printf '\t')" read -r sid sname sstatus sdetail; do
		printf '| %s | %s | **%s** | %s |\n' "$sid" "$sname" "$sstatus" "$sdetail"
	done < "$RESULTS_FILE"

	if [ "$FAILURES" -gt 0 ]; then
		printf '\n<details><summary>Redacted failure tails</summary>\n\n'
		for lf in "$LOG_DIR"/*.log; do
			[ -f "$lf" ] || continue
			printf '#### %s\n```\n' "$(basename "$lf")"
			tail -n 30 "$lf"
			printf '```\n\n'
		done
		printf '</details>\n'
	fi
}

REDACTED_REPORT=$(generate_report | redact_text)

if [ -n "$REPORT_PATH" ]; then
	printf '%s\n' "$REDACTED_REPORT" > "$REPORT_PATH"
else
	printf '%s\n' "$REDACTED_REPORT"
fi

[ "$FAILURES" -eq 0 ]
