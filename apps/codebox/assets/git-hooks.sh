# codebox git-hooks installer.
#
# Runs at every guest start (the start script runs on every boot, so a model
# change takes effect at the next start). It writes the two commit trailers
# the guest stamps on every commit, then installs a hook dispatcher plus one
# wrapper per standard git hook name in CODEBOX_GIT_HOOKS_DIR. The hooks are
# activated through the git environment configuration (GIT_CONFIG_*), which
# the harness and agent processes inherit; that environment wins over a
# repo-local core.hooksPath (husky and similar), which is why the wrappers
# also delegate to the repo's own hooks (see the dispatcher).
#
# This fragment is concatenated with the guest prep scripts, which run under
# `set -eu`, so it never exits on its own; the dispatcher it writes is the
# only part that exits, and it does so as an independent hook process.

codebox_gh_hooks_dir="${CODEBOX_GIT_HOOKS_DIR:-/etc/codebox/git-hooks}"
codebox_gh_trailers="${CODEBOX_COMMIT_TRAILERS_FILE:-/var/lib/codebox/commit-trailers}"

# The trailer values travel in the sandbox environment. Empty means unknown;
# newlines are stripped so a value can never forge a second trailer line.
codebox_gh_version="$(printf '%s' "${CODEBOX_TRAILER_VERSION:-}" | tr -d '\r\n')"
codebox_gh_agent="$(printf '%s' "${CODEBOX_TRAILER_AGENT:-}" | tr -d '\r\n')"
codebox_gh_model="$(printf '%s' "${CODEBOX_TRAILER_MODEL:-}" | tr -d '\r\n')"
[ -n "$codebox_gh_version" ] || codebox_gh_version="unknown"
[ -n "$codebox_gh_agent" ] || codebox_gh_agent="unknown"
if [ -z "$codebox_gh_model" ] || [ "${codebox_gh_model#*/}" = "$codebox_gh_model" ]; then
  codebox_gh_provider="unknown"
else
  codebox_gh_provider="${codebox_gh_model%%/*}"
fi
[ -n "$codebox_gh_model" ] || codebox_gh_model="unknown"

mkdir -p "$codebox_gh_hooks_dir"
mkdir -p "$(dirname "$codebox_gh_trailers")"
printf 'Assisted-by: codebox %s (%s)\nCo-Authored-By: %s (%s)\n' \
  "$codebox_gh_version" "$codebox_gh_agent" "$codebox_gh_model" "$codebox_gh_provider" \
  > "$codebox_gh_trailers"

# The dispatcher is generated with the trailers path baked in, so no
# environment is needed at commit time.
{
  printf '#!/bin/sh\nset -eu\ncodebox_gh_trailers_file="%s"\ncodebox_gh_hooks_dir="%s"\n' "$codebox_gh_trailers" "$codebox_gh_hooks_dir"
  cat <<'CODEBOX_GH_DISPATCH'
name="$1"
shift

assisted=""
coauthored=""
if [ -r "$codebox_gh_trailers_file" ]; then
  assisted="$(sed -n '1p' "$codebox_gh_trailers_file" 2>/dev/null || true)"
  coauthored="$(sed -n '2p' "$codebox_gh_trailers_file" 2>/dev/null || true)"
fi
[ -n "$assisted" ] || assisted="Assisted-by: codebox unknown (unknown)"
[ -n "$coauthored" ] || coauthored="Co-Authored-By: unknown (unknown)"

# prepare-commit-msg: stamp the trailers onto the commit message. The file
# comes in read-write from git; addIfDifferent appends once and never
# duplicates. A failure must not block the commit.
case "$name" in
  prepare-commit-msg)
    git interpret-trailers --in-place --if-exists addIfDifferent \
      --trailer "$assisted" --trailer "$coauthored" "$1" || true
    ;;
esac

# pre-push: refuse the push when a clear-text forge token is found in the push
# environment, the remote URL, or the lines added by the pushed commits. Only
# the place is printed, never the value. The grep patterns are quiet (-q), and
# a token needs one character after its prefix. The placeholder ($MSB_...)
# never matches. Stdin (the ref lines) is replayed for the repo's own hook.
case "$name" in
  pre-push)
    codebox_gh_re='(^|[^A-Za-z0-9_])(gh[pousr]_[A-Za-z0-9]+|github_pat_[A-Za-z0-9_]+|glpat-[A-Za-z0-9_-]+)'
    codebox_gh_remote="${1:-}"
    codebox_gh_url="${2:-}"
    codebox_gh_tmp="$(mktemp)" || {
      printf '%s\n' "codebox : push refusé, contrôle impossible (fichier temporaire)." >&2
      exit 1
    }
    cat > "$codebox_gh_tmp"
    codebox_gh_hit=""
    if env | grep -E -q "$codebox_gh_re"; then
      codebox_gh_hit="dans l'environnement"
    elif printf '%s\n' "$codebox_gh_url" | grep -E -q "$codebox_gh_re"; then
      codebox_gh_hit="dans l'URL du remote"
    else
      while read -r codebox_gh_lref codebox_gh_lsha codebox_gh_rref codebox_gh_rsha; do
        # An all-zero local sha is a branch deletion: nothing is pushed.
        case "$codebox_gh_lsha" in
          *[!0]*) ;;
          *) continue ;;
        esac
        # Only commits the remote does not have yet. A new branch falls back
        # to the remote's refs, or to the full history when there are none.
        codebox_gh_excl="--remotes=$codebox_gh_remote"
        case "$codebox_gh_rsha" in
          *[!0]*)
            if git cat-file -e "$codebox_gh_rsha^{commit}" 2>/dev/null; then
              codebox_gh_excl="^$codebox_gh_rsha"
            fi
            ;;
        esac
        if git log -p --format= --no-color --no-ext-diff --no-textconv \
          "$codebox_gh_lsha" "$codebox_gh_excl" 2>/dev/null \
          | grep -v '^+++ ' | grep '^+' | grep -E -q "$codebox_gh_re"; then
          codebox_gh_hit="dans les commits poussés"
          break
        fi
      done < "$codebox_gh_tmp"
    fi
    if [ -n "$codebox_gh_hit" ]; then
      rm -f "$codebox_gh_tmp"
      printf 'codebox : push refusé, un jeton de forge en clair est présent %s. Retirez-le puis relancez le push.\n' "$codebox_gh_hit" >&2
      exit 1
    fi
    exec 0<"$codebox_gh_tmp"
    rm -f "$codebox_gh_tmp"
    ;;
esac

# Delegate to the repo's own hook, if any. The repo-local core.hooksPath wins
# (resolved against the worktree root when relative, husky style); otherwise
# the git-common-dir hooks directory is used, like git itself resolves it.
# Our own directory is skipped so a repo that pins the codebox hooks locally
# cannot loop.
d="$(git config --local --get core.hooksPath 2>/dev/null || true)"
case "$d" in
  "")
    d="$(git rev-parse --git-common-dir 2>/dev/null || true)"
    case "$d" in
      "") exit 0 ;;
    esac
    d="$d/hooks"
    ;;
  ./*|../*)
    top="$(git rev-parse --show-toplevel 2>/dev/null || true)"
    case "$top" in
      "") exit 0 ;;
    esac
    d="$top/$d"
    ;;
esac
case "$d" in
  "$codebox_gh_hooks_dir") exit 0 ;;
esac
if [ -x "$d/$name" ]; then
  exec "$d/$name" "$@"
fi
exit 0
CODEBOX_GH_DISPATCH
} > "$codebox_gh_hooks_dir/codebox-dispatch"
chmod 0755 "$codebox_gh_hooks_dir/codebox-dispatch"

# One wrapper per standard git hook name. Each runs the dispatcher with its
# own name and passes every argument through, so pre-push keeps its stdin.
for codebox_gh_name in pre-commit prepare-commit-msg commit-msg post-commit pre-push pre-rebase post-checkout post-merge; do
  {
    printf '#!/bin/sh\nexec "%s/codebox-dispatch" %s "$@"\n' "$codebox_gh_hooks_dir" "$codebox_gh_name"
  } > "$codebox_gh_hooks_dir/$codebox_gh_name"
  chmod 0755 "$codebox_gh_hooks_dir/$codebox_gh_name"
done
