#!/usr/bin/env bash
# Deploy gate: succeeds only if GitHub Actions CI passed on the given commit of main.
#
#   require-green-ci.sh <full-40-char-commit-sha>
#
# Exit codes:
#   0  CI passed on this commit (a completed, successful "CI" run on main, started by a push
#      or by the "Run workflow" button). Docs-only runs count: their code already passed.
#   1  refuse: CI failed or was cancelled, no CI run exists for this commit, or GitHub could
#      not be asked (network, HTTP error). The gate never guesses: no answer means no deploy.
#   2  wait: CI is still running (or queued) for this commit and has not passed yet.
#
# Used in two places on VPS2 (see docs/guides/operations/dev-hosting.md, "CI deploy gate"):
#   1. every deploy package calls the installed copy before it changes anything;
#   2. the Git reference-transaction hook calls it before VPS2's main may move forward.
# The repository is public, so no token is needed (GitHub allows 60 such requests per hour
# per IP address). CI_GATE_TOKEN, if set, is sent as a bearer token.
#
# Settings (defaults are the real values; the self-test points CI_GATE_API at a fake server):
#   CI_GATE_API       https://api.github.com
#   CI_GATE_REPO      Transmogriffy-Global-Private-Limited/ev-cms-backend-new
#   CI_GATE_WORKFLOW  ci.yml
#   CI_GATE_BRANCH    main
set -uo pipefail

api="${CI_GATE_API:-https://api.github.com}"
repo="${CI_GATE_REPO:-Transmogriffy-Global-Private-Limited/ev-cms-backend-new}"
workflow="${CI_GATE_WORKFLOW:-ci.yml}"
branch="${CI_GATE_BRANCH:-main}"
sha="${1:-}"

say() { echo "[ci-gate] $*" >&2; }
refuse() { say "REFUSED: $*"; exit 1; }

[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || refuse "expected a full 40-character commit id, got '${sha}'"
command -v curl >/dev/null 2>&1 || refuse 'curl is not installed'
command -v jq >/dev/null 2>&1 || refuse 'jq is not installed'

short="${sha:0:7}"
url="${api}/repos/${repo}/actions/workflows/${workflow}/runs?head_sha=${sha}&branch=${branch}&per_page=100"
body="$(mktemp)"
trap 'rm -f "$body"' EXIT
auth=()
[[ -n "${CI_GATE_TOKEN:-}" ]] && auth=(-H "Authorization: Bearer ${CI_GATE_TOKEN}")

say "asking GitHub whether CI passed on ${branch} commit ${short}"
code="$(curl -sS --max-time 20 --retry 2 --retry-delay 3 -o "$body" -w '%{http_code}' \
  -H 'Accept: application/vnd.github+json' -H 'X-GitHub-Api-Version: 2022-11-28' \
  "${auth[@]}" "$url" 2>&1)" || refuse "could not reach GitHub (${code}); deploy waits until GitHub answers"
[[ "$code" == 200 ]] || refuse "GitHub answered HTTP ${code}: $(head -c 300 "$body" | tr '\n' ' ')"

# Only runs for exactly this commit on this branch, started by a push or the Run workflow button.
runs="$(jq -c --arg sha "$sha" --arg br "$branch" '[.workflow_runs[]?
          | select(.head_sha == $sha and .head_branch == $br and (.event == "push" or .event == "workflow_dispatch"))
          | {status, conclusion, event, url: .html_url}]' "$body" 2>/dev/null)" \
  || refuse 'GitHub answer was not the expected JSON'

total="$(jq 'length' <<<"$runs")"
passed="$(jq '[.[] | select(.status == "completed" and .conclusion == "success")] | length' <<<"$runs")"
running="$(jq '[.[] | select(.status != "completed")] | length' <<<"$runs")"

if (( passed > 0 )); then
  say "PASS: CI passed on ${branch} ${short} ($(jq -r '[.[] | select(.status == "completed" and .conclusion == "success")][0].url' <<<"$runs"))"
  exit 0
fi
if (( running > 0 )); then
  say "WAIT: CI is still running on ${branch} ${short} ($(jq -r '[.[] | select(.status != "completed")][0].url' <<<"$runs"))."
  say "      Wait until it shows a green tick in the Actions tab, then run the deploy again."
  exit 2
fi
if (( total == 0 )); then
  refuse "no CI run found for ${branch} ${short}. Was it pushed to ${branch} on GitHub? Check the Actions tab."
fi
refuse "CI did not pass on ${branch} ${short}: $(jq -r '[.[] | "\(.event) \(.conclusion)"] | join(", ")' <<<"$runs") ($(jq -r '.[0].url' <<<"$runs")). Fix main first."
