# WI-20261207 VPS2 deploy refuses main commits without green CI

- Status: Done. On `main` as `1466949` (CI green). Installed on VPS2 on 2026-12-07 (owner report; install output not seen). Archived 2026-12-07.
- Development-plan reference: none (operations). Follows `docs/work/archive/WI-20261207-ci-on-push.md`.
- Outcome: a VPS2 deploy can only take a `main` commit whose GitHub Actions CI run passed.
- Owner decisions (2026-12-07): the check runs on VPS2 against the exact commit it fetched; no override; docs-only green runs count; manual "Run workflow" runs on `main` count; deploy packages drop `go vet`/`go test` on VPS2 and keep `go build`; add the VPS2 Git hook as a second lock.
- Claimed surfaces: `scripts/deploy/` (new: `require-green-ci.sh`, `vps2-reference-transaction-hook.sh`, `install-vps2-ci-gate.sh`, `test-ci-gate.sh`), one step in `.github/workflows/ci.yml` (gate self-test), `docs/guides/operations/dev-hosting.md` ("CI Deploy Gate").
- Non-goals: no app code, database, service or systemd change; no GitHub branch protection; the database-copy migration rehearsal is a separate slice.
- Verification (cloud sandbox, 2026-12-07): `bash scripts/deploy/test-ci-gate.sh` 38/38 (13 GitHub answers incl. running/failed/cancelled/re-run/pull_request/other branch/HTTP 500/unreachable; installer first/re-run/foreign hook; hook: green ff-merge, red ff-merge/pull/reset refused with files put back and local edits kept, running then green re-run, rollback with GitHub down makes no call, forward move with GitHub down refused, other branches free, deleting main refused); `shellcheck` clean; real GitHub API answers PASS for `99a56d6` on `main`. Not verified: the installer and hook on VPS2 itself (Git version there unknown; VPS2 reaches api.github.com and has jq + python3).
- Handoff: after merge to `main`, install once on VPS2 (command in dev-hosting.md); every later deploy package calls `.git/hooks/require-green-ci.sh "$TARGET"`.
