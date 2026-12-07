#!/usr/bin/env bash
# transev-ci-gate-hook (marker used by install-vps2-ci-gate.sh; keep this line)
#
# Git "reference-transaction" hook for VPS2's checkout (/root/ev-cms-backend-new).
# Installed as .git/hooks/reference-transaction by scripts/deploy/install-vps2-ci-gate.sh.
# It is the safety net behind the deploy packages' own CI check: whatever tries to move
# VPS2's local main FORWARD (a deploy package, git pull, git merge, git reset), Git asks this
# hook first, and the hook refuses unless GitHub CI passed on the new commit.
#
# Allowed without asking GitHub: moving main BACK to an older commit (rollback), and every
# other ref (git fetch updating origin/main, tags, other branches).
#
# Git updates the files before it moves main during a fast-forward. When this hook refuses,
# it puts the files back to the commit main still points at (keeping unrelated local edits),
# so a refused pull or merge leaves a clean checkout.
set -uo pipefail

state="${1:-}"
gate_branch="${CI_GATE_BRANCH:-main}"
ref="refs/heads/${gate_branch}"
zero='0000000000000000000000000000000000000000'
say() { echo "[ci-gate hook] $*" >&2; }

case "$state" in
prepared | aborted) ;;
*) cat >/dev/null; exit 0 ;;
esac

old='' new=''
while read -r o n r; do
  # Git may report the old value as all zeros when it was not checked (e.g. update-ref -d).
  if [[ "$r" == "$ref" && ("$o" != "$n" || "$n" == "$zero") ]]; then old="$o"; new="$n"; fi
done
[[ -n "$new" ]] || exit 0

if [[ "$state" == aborted ]]; then
  # Undo a half-done fast-forward: files and index already at $new, main still at $old.
  if [[ "$old" != "$zero" && "$new" != "$zero" ]] \
    && [[ "$(git rev-parse -q --verify HEAD 2>/dev/null)" == "$old" ]] \
    && [[ "$(git write-tree 2>/dev/null)" == "$(git rev-parse -q --verify "${new}^{tree}")" ]]; then
    if git read-tree -m -u "$new" "$old"; then
      say "files put back to ${old:0:7}; checkout is unchanged"
    else
      say "could not put files back to ${old:0:7}; run 'git status' and 'git reset --keep HEAD'"
    fi
  fi
  exit 0
fi

# state == prepared: decide.
if [[ "$new" == "$zero" ]]; then
  say "REFUSED: deleting ${gate_branch} on VPS2 is not allowed"
  exit 1
fi
if [[ "$old" != "$zero" ]] && git merge-base --is-ancestor "$new" "$old" 2>/dev/null; then
  say "moving ${gate_branch} back from ${old:0:7} to ${new:0:7} (rollback): allowed without a CI check"
  exit 0
fi
gate="$(git rev-parse --git-path hooks)/require-green-ci.sh"
if [[ ! -x "$gate" ]]; then
  say "REFUSED: ${gate} is missing; reinstall with scripts/deploy/install-vps2-ci-gate.sh"
  exit 1
fi
if "$gate" "$new"; then
  exit 0
fi
say "REFUSED: VPS2's ${gate_branch} stays at ${old:0:7}; it may move to ${new:0:7} only after CI passes on it"
exit 1
