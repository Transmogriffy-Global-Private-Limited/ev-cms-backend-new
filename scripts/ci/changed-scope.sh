#!/usr/bin/env bash
# Decides how much CI must run for a push.
#
#   scripts/ci/changed-scope.sh <base-sha> <after-sha>
#
# <base-sha> is normally the last commit on the branch whose CI run passed.
#
# Prints "scope=docs" when EVERY changed file is documentation (any *.md file, or any
# non-Go file under docs/), otherwise "scope=full". Falls back to "full" whenever the
# range cannot be computed (no earlier passing run, force-push, manual run).
# When GITHUB_OUTPUT is set the line is also appended there for later jobs.
set -euo pipefail

before="${1:-}"
after="${2:-HEAD}"
scope=full
reason=''

if [[ -z "$before" || "$before" =~ ^0+$ ]]; then
  reason='no earlier passing commit to compare with (first run on this branch?)'
elif ! git cat-file -e "${before}^{commit}" 2>/dev/null || ! git merge-base --is-ancestor "$before" "$after"; then
  reason="previous commit ${before} is not in this branch's history (force-push?)"
else
  mapfile -t files < <(git diff --name-only "$before" "$after")
  if [[ ${#files[@]} -eq 0 ]]; then
    reason='no file changes in this push'
  else
    echo "Files changed in this push (${#files[@]}):"
    printf '  %s\n' "${files[@]}"
    non_docs=()
    for f in "${files[@]}"; do
      if [[ "$f" == *.md ]]; then continue; fi
      if [[ "$f" == docs/* && "$f" != *.go ]]; then continue; fi
      non_docs+=("$f")
    done
    if [[ ${#non_docs[@]} -eq 0 ]]; then
      scope=docs
      reason='only documentation files changed'
    else
      reason="${#non_docs[@]} non-documentation file(s) changed, e.g. ${non_docs[0]}"
    fi
  fi
fi

echo "Scope: ${scope} (${reason})"
echo "scope=${scope}"
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  echo "scope=${scope}" >>"$GITHUB_OUTPUT"
fi
