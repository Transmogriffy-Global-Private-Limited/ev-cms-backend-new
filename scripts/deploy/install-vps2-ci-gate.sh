#!/usr/bin/env bash
# One-time (and re-runnable) installer for the CI deploy gate in VPS2's checkout.
#
#   install-vps2-ci-gate.sh [--repo DIR] [--source-ref REF]
#
#   --repo DIR        checkout to protect (default /root/ev-cms-backend-new)
#   --source-ref REF  commit to take the gate files from (default: FETCH_HEAD after
#                     "git fetch origin main"; the files must exist in that commit)
#
# Installs into the checkout's hooks folder (inside .git, so pulls and deploys never change it):
#   require-green-ci.sh       asks GitHub whether CI passed on a commit (deploy packages call it)
#   reference-transaction     Git hook: VPS2's main may only move forward to a CI-green commit
# Refuses to overwrite a reference-transaction hook that it did not install.
# Changes nothing else: no service, binary, database or branch is touched.
set -Eeuo pipefail

repo=/root/ev-cms-backend-new
source_ref=''
while (($#)); do
  case "$1" in
  --repo) repo="$2"; shift 2 ;;
  --source-ref) source_ref="$2"; shift 2 ;;
  *) echo "unknown argument: $1" >&2; exit 1 ;;
  esac
done

say() { echo "[ci-gate install] $*"; }
fail() { echo "[ci-gate install] STOP: $*" >&2; exit 1; }
marker='transev-ci-gate-hook'

cd "$repo" || fail "no checkout at $repo"
git rev-parse --is-inside-work-tree >/dev/null 2>&1 || fail "$repo is not a Git checkout"
for tool in git curl jq; do command -v "$tool" >/dev/null 2>&1 || fail "$tool is not installed"; done
gitver="$(git version | awk '{print $3}')"
printf '%s\n%s\n' 2.28 "$gitver" | sort -V -C || fail "Git $gitver is too old; the reference-transaction hook needs Git 2.28 or newer"

if [[ -z "$source_ref" ]]; then
  say 'fetching GitHub main to take the gate files from it'
  git fetch -q origin main
  source_ref=FETCH_HEAD
fi
src="$(git rev-parse --verify "${source_ref}^{commit}")" || fail "unknown --source-ref $source_ref"
for f in require-green-ci.sh vps2-reference-transaction-hook.sh; do
  git cat-file -e "${src}:scripts/deploy/${f}" 2>/dev/null || fail "commit ${src:0:7} has no scripts/deploy/${f}; merge the gate to main first"
done

hooks="$(git rev-parse --git-path hooks)"
[[ "$hooks" = /* ]] || hooks="$repo/$hooks"
mkdir -p "$hooks"
target="$hooks/reference-transaction"
if [[ -e "$target" ]] && ! grep -q "$marker" "$target"; then
  fail "$target already exists and was not installed by this script; inspect it first"
fi

tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
git show "${src}:scripts/deploy/require-green-ci.sh" >"$tmp/require-green-ci.sh"
git show "${src}:scripts/deploy/vps2-reference-transaction-hook.sh" >"$tmp/reference-transaction"
if ! bash -n "$tmp/require-green-ci.sh" || ! bash -n "$tmp/reference-transaction"; then fail 'gate files do not parse'; fi
install -m 755 "$tmp/require-green-ci.sh" "$hooks/require-green-ci.sh"
install -m 755 "$tmp/reference-transaction" "$target"
echo "${src}" >"$hooks/ci-gate-installed-from"
say "installed from commit ${src:0:7} into $hooks"
say "  $hooks/require-green-ci.sh"
say "  $target"

say "smoke check: asking GitHub about the commit the files came from (${src:0:7})"
set +e
"$hooks/require-green-ci.sh" "$src"
rc=$?
set -e
case "$rc" in
0) say 'smoke check PASS: GitHub answered and CI is green on that commit' ;;
2) say 'smoke check: GitHub answered; CI is still running on that commit (the gate works)' ;;
*) say 'smoke check: the gate refused (read the line above). The gate is installed; deploys will refuse until GitHub says CI passed.' ;;
esac
say "VPS2's main is at $(git rev-parse --short HEAD); from now on it moves forward only to CI-green commits."
echo 'CI_GATE_INSTALL=DONE'
