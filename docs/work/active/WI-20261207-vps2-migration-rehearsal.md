# WI-20261207 Migration rehearsal on a copy of VPS2's database

- Status: candidate on `anubhab-claude` (slice 2 of the CI follow-ups). Owner: Claude. Collaborators: Anubhab Dey. Started 2026-12-07.
- Development-plan reference: none (operations). Related: `docs/work/archive/WI-20261207-vps2-ci-deploy-gate.md`.
- Outcome: before a deploy migrates the live database, the same migrations run on a scratch copy of it on VPS2; the deploy stops if they fail or change existing data unexpectedly.
- Owner decisions (2026-12-07): rehearse only when the deploy has new migrations; refuse if free disk is under 2 x database size + 3 GiB; always drop the copy; no data leaves VPS2.
- Claimed surfaces: `scripts/deploy/rehearse-migrations.sh`, `scripts/deploy/test-rehearse-migrations.sh` (new), `docs/guides/operations/dev-hosting.md` ("Migration Rehearsal On A Database Copy").
- Non-goals: no app code, migration, service or live-database change; not run by CI (needs a local PostgreSQL server and the `postgres` OS user); deploy packages are written per release and call the script.
- Verification (cloud sandbox, 2026-12-07): `test-rehearse-migrations.sh` 25/25 on PostgreSQL 19.0 and on 16 (live copy at 000092 with app-owned database and data; PASS with package dump and own dump; NOT_NEEDED; failing migration -> FAIL with live ledger untouched; backfill -> FAIL, and PASS with `--allow-row-changes`; foreign scratch -> REFUSED; marked leftover -> dropped; wrong `.env` database -> REFUSED; keyword DSN; missing tool; 256 MB filesystem -> REFUSED for disk; TERM mid-run -> copy dropped); `shellcheck` clean. Not verified on VPS2 itself: `pg_hba` must let the app user reach `devevcmsnewdb_rehearsal` (check with `--check`).
