#!/usr/bin/env bash
# ok/bad always return 0, so 'check && ok || bad' is safe in this file.
# shellcheck disable=SC2015,SC2001
# Self-test for the CI deploy gate (require-green-ci.sh, the VPS2 Git hook and its installer).
# Runs entirely locally: a fake GitHub API (python3) and throwaway Git repositories.
# Needs bash, git (2.28+), curl, jq and python3. Exit 0 = every case passed.
#
#   bash scripts/deploy/test-ci-gate.sh
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
gate="$here/require-green-ci.sh"
work="$(mktemp -d)"
server_pid=''
cleanup() { [[ -n "$server_pid" ]] && kill "$server_pid" 2>/dev/null; rm -rf "$work"; }
trap cleanup EXIT

pass=0 failed=0
ok() { echo "  PASS  $*"; pass=$((pass + 1)); }
bad() { echo "  FAIL  $*"; failed=$((failed + 1)); }
expect_rc() { # name expected-rc command...
  local name="$1" want="$2"; shift 2
  local out rc
  out="$("$@" 2>&1)"; rc=$?
  if [[ "$rc" == "$want" ]]; then ok "$name (exit $rc)"; else bad "$name: exit $rc, expected $want"; echo "$out" | sed 's/^/        /'; fi
}

# ---- fake GitHub API -------------------------------------------------------------------
fixtures="$work/fixtures"; mkdir -p "$fixtures"
port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
cat >"$work/server.py" <<'PY'
import http.server, json, os, sys, urllib.parse
fixtures, log = sys.argv[1], sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        u = urllib.parse.urlparse(self.path); q = urllib.parse.parse_qs(u.query)
        sha = q.get("head_sha", [""])[0]
        with open(log, "a") as f: f.write(sha + "\n")
        if u.path != "/repos/acme/app/actions/workflows/ci.yml/runs" or q.get("branch") != ["main"]:
            self.send_response(404); self.end_headers(); return
        p = os.path.join(fixtures, sha)
        if os.path.exists(p + ".http500"):
            self.send_response(500); self.end_headers(); self.wfile.write(b'{"message":"boom"}'); return
        runs = json.load(open(p + ".json")) if os.path.exists(p + ".json") else []
        body = json.dumps({"total_count": len(runs), "workflow_runs": [
            {"head_sha": sha, "head_branch": r.get("branch", "main"), "event": r.get("event", "push"),
             "status": r["status"], "conclusion": r.get("conclusion"),
             "html_url": "https://example.invalid/run"} for r in runs]}).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers()
        self.wfile.write(body)
http.server.HTTPServer(("127.0.0.1", int(sys.argv[3])), H).serve_forever()
PY
python3 "$work/server.py" "$fixtures" "$work/requests.log" "$port" &
server_pid=$!
for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:$port/" && break; sleep 0.1; done
export CI_GATE_API="http://127.0.0.1:$port" CI_GATE_REPO=acme/app
fixture() { echo "$2" >"$fixtures/$1.json"; }

echo '1) require-green-ci.sh answers'
s() { printf '%039d%s' 0 "$1"; }
fixture "$(s 1)" '[{"status":"completed","conclusion":"success"}]'
fixture "$(s 2)" '[{"status":"completed","conclusion":"success","event":"workflow_dispatch"}]'
fixture "$(s 3)" '[{"status":"in_progress"}]'
fixture "$(s 4)" '[{"status":"completed","conclusion":"failure"}]'
fixture "$(s 5)" '[{"status":"completed","conclusion":"cancelled"}]'
fixture "$(s 6)" '[{"status":"completed","conclusion":"failure"},{"status":"completed","conclusion":"success","event":"workflow_dispatch"}]'
fixture "$(s 7)" '[{"status":"completed","conclusion":"success","event":"pull_request"}]'
fixture "$(s 8)" '[{"status":"queued"},{"status":"completed","conclusion":"failure"}]'
fixture "$(s 9)" '[{"status":"completed","conclusion":"success","branch":"anubhab-work"}]'
touch "$fixtures/$(s a).http500"
expect_rc 'push run passed -> deploy'                        0 "$gate" "$(s 1)"
expect_rc 'manual Run workflow passed -> deploy'             0 "$gate" "$(s 2)"
expect_rc 'still running -> wait'                            2 "$gate" "$(s 3)"
expect_rc 'failed -> refuse'                                 1 "$gate" "$(s 4)"
expect_rc 'cancelled -> refuse'                              1 "$gate" "$(s 5)"
expect_rc 'failed, then passed on re-run -> deploy'          0 "$gate" "$(s 6)"
expect_rc 'only a pull_request run passed -> refuse'         1 "$gate" "$(s 7)"
expect_rc 'queued + an older failure -> wait'                2 "$gate" "$(s 8)"
expect_rc 'passed on another branch only -> refuse'          1 "$gate" "$(s 9)"
expect_rc 'no CI run at all -> refuse'                       1 "$gate" "$(s b)"
expect_rc 'GitHub HTTP 500 -> refuse'                        1 "$gate" "$(s a)"
expect_rc 'short commit id -> refuse'                        1 "$gate" abc1234
expect_rc 'GitHub unreachable -> refuse'                     1 env CI_GATE_API=http://127.0.0.1:9 "$gate" "$(s 1)"

echo '2) VPS2 Git hook + installer on a throwaway checkout'
export GIT_CONFIG_GLOBAL="$work/gitconfig" GIT_CONFIG_NOSYSTEM=1
git config --global user.name test; git config --global user.email test@example.invalid
git config --global init.defaultBranch main; git config --global advice.detachedHead false
git init -q --bare "$work/origin.git"
git clone -q "$work/origin.git" "$work/dev" 2>/dev/null
cd "$work/dev" || exit 1
mkdir -p scripts/deploy
cp "$here/require-green-ci.sh" "$here/vps2-reference-transaction-hook.sh" "$here/install-vps2-ci-gate.sh" scripts/deploy/
echo v1 >app.txt; echo keep >other.txt; git add -A; git commit -qm c1; git push -q origin main
c1="$(git rev-parse HEAD)"
git clone -q "$work/origin.git" "$work/vps2"
echo v2 >app.txt; git commit -qam c2; git push -q origin main; c2="$(git rev-parse HEAD)"
fixture "$c1" '[{"status":"completed","conclusion":"success"}]'
fixture "$c2" '[{"status":"completed","conclusion":"success"}]'

expect_rc 'installer: first install'                 0 bash "$here/install-vps2-ci-gate.sh" --repo "$work/vps2"
expect_rc 'installer: re-run is fine'                0 bash "$here/install-vps2-ci-gate.sh" --repo "$work/vps2"
[[ -x "$work/vps2/.git/hooks/reference-transaction" && -x "$work/vps2/.git/hooks/require-green-ci.sh" ]] \
  && ok 'installer: both files installed' || bad 'installer: files missing'
cp "$work/vps2/.git/hooks/reference-transaction" "$work/saved-hook"
echo '#!/bin/sh' >"$work/vps2/.git/hooks/reference-transaction"
expect_rc 'installer: refuses a foreign hook'        1 bash "$here/install-vps2-ci-gate.sh" --repo "$work/vps2"
cp "$work/saved-hook" "$work/vps2/.git/hooks/reference-transaction"

cd "$work/vps2" || exit 1
head_is() { [[ "$(git rev-parse HEAD)" == "$1" ]]; }
clean() { [[ -z "$(git status --porcelain --untracked-files=no)" ]]; }

# green forward move
git fetch -q origin main
expect_rc 'hook: ff-merge to a green commit'         0 git merge -q --ff-only FETCH_HEAD
head_is "$c2" && clean && ok 'hook: main moved to green commit, clean' || bad 'hook: green move state wrong'

# red forward move, with an unrelated local edit and an untracked file
cd "$work/dev" || exit 1; echo v3 >app.txt; git commit -qam c3; git push -q origin main; c3="$(git rev-parse HEAD)"
fixture "$c3" '[{"status":"completed","conclusion":"failure"}]'
cd "$work/vps2" || exit 1; echo local >>other.txt; echo scratch >untracked.txt
git fetch -q origin main
expect_rc 'hook: git fetch of a red main is allowed' 0 true
expect_rc 'hook: ff-merge to a red commit refused'   128 git merge -q --ff-only FETCH_HEAD
head_is "$c2" && [[ "$(cat app.txt)" == v2 ]] && ok 'hook: main and files stay at the green commit' || bad "hook: after refused merge HEAD=$(git rev-parse --short HEAD) app.txt=$(cat app.txt)"
[[ "$(git status --porcelain)" == $' M other.txt\n?? untracked.txt' ]] && ok 'hook: unrelated local edit + untracked file kept' || { bad 'hook: local changes not as before'; git status --short; }
git checkout -q -- other.txt; rm -f untracked.txt
expect_rc 'hook: git pull --ff-only to red refused'  128 git pull -q --ff-only origin main
head_is "$c2" && clean && ok 'hook: pull refused, checkout clean' || { bad 'hook: pull left a mess'; git status --short; }
expect_rc 'hook: git reset --hard to red refused'    128 git reset -q --hard "$c3"
head_is "$c2" && clean && [[ "$(cat app.txt)" == v2 ]] && ok 'hook: reset refused, main and files unchanged' || { bad "hook: after refused reset HEAD=$(git rev-parse --short HEAD) app.txt=$(cat app.txt)"; git status --short; }

# still running -> refused (wait), then passes
fixture "$c3" '[{"status":"in_progress"}]'
expect_rc 'hook: CI still running -> refused'        128 git merge -q --ff-only FETCH_HEAD
fixture "$c3" '[{"status":"completed","conclusion":"failure"},{"status":"completed","conclusion":"success","event":"workflow_dispatch"}]'
expect_rc 'hook: after a green re-run -> allowed'    0 git merge -q --ff-only FETCH_HEAD
head_is "$c3" && clean && ok 'hook: main at re-run-green commit' || bad 'hook: state wrong after green re-run'

# rollback needs no GitHub
: >"$work/requests.log"
expect_rc 'hook: rollback (reset --keep to older) allowed with GitHub down' 0 env CI_GATE_API=http://127.0.0.1:9 git reset -q --keep "$c1"
head_is "$c1" && [[ ! -s "$work/requests.log" ]] && ok 'hook: rollback made no GitHub call' || bad 'hook: rollback state wrong'

# GitHub down blocks forward
expect_rc 'hook: forward move with GitHub down refused' 128 env CI_GATE_API=http://127.0.0.1:9 git merge -q --ff-only "$c2"
head_is "$c1" && clean && ok 'hook: main stays put when GitHub is down' || bad 'hook: moved with GitHub down'

# other branches are not gated
expect_rc 'hook: other branches not gated'           0 git branch -q scratch "$c3"
expect_rc 'hook: deleting main refused'              128 git update-ref -d refs/heads/main
expect_rc 'hook: deleting main (old value given) refused' 128 git update-ref -d refs/heads/main "$c1"
head_is "$c1" && ok 'hook: main still exists' || bad 'hook: main was deleted'

echo
echo "CI gate self-test: ${pass} passed, ${failed} failed"
((failed == 0))
