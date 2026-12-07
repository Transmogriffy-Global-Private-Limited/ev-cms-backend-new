#!/usr/bin/env bash
# Self-test for rehearse-migrations.sh on a throwaway PostgreSQL cluster that imitates VPS2
# (a "live" database owned by an app user, migrated to all-but-the-newest migration, with rows).
# Not run by CI. Needs root, an OS user "postgres", sudo, Go, and PostgreSQL server binaries:
#
#   sudo bash scripts/deploy/test-rehearse-migrations.sh /usr/lib/postgresql/16/bin
#
# ok/bad always return 0, so 'check && ok || bad' is safe in this file.
# shellcheck disable=SC2015,SC2001
set -uo pipefail

pgbin="${1:?usage: test-rehearse-migrations.sh <postgresql-bin-dir>}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
src="$(cd "$here/../.." && pwd)"
work="$(mktemp -d /var/tmp/rehearse-test.XXXXXX)"; chmod 755 "$work"
port=55499
export PGHOST="$work/sock" PGPORT=$port PG_AS="sudo -u postgres" PATH="$pgbin:$PATH"
cleanup() { sudo -u postgres "$pgbin/pg_ctl" -D "$work/pgdata" -m immediate stop >/dev/null 2>&1; rm -rf "$work"; }
trap cleanup EXIT
pass=0 failed=0
ok() { echo "  PASS  $*"; pass=$((pass + 1)); }
bad() { echo "  FAIL  $*"; failed=$((failed + 1)); }
run() { # name expected-rc expected-final-line-prefix args...
  local name="$1" want="$2" line="$3"; shift 3
  local out rc
  out="$(bash "$work/vps2/scripts/deploy/rehearse-migrations.sh" --repo "$work/vps2" "$@" 2>&1)"; rc=$?
  echo "$out" >"$work/last.log"
  if [[ "$rc" == "$want" && "$(tail -1 <<<"$out")" == "$line"* ]]; then ok "$name (exit $rc: $(tail -1 <<<"$out" | cut -c1-90))"
  else bad "$name: exit $rc, last line: $(tail -1 <<<"$out")"; sed 's/^/        /' <<<"$out" | tail -25; fi
}
q() { sudo -u postgres env PGHOST="$PGHOST" PGPORT=$port "$pgbin/psql" -XAtq -d "$1" -c "$2"; }
scratch_gone() { [[ "$(q postgres "SELECT count(*) FROM pg_database WHERE datname = 'devevcmsnewdb_rehearsal'")" == 0 ]]; }

echo '0) throwaway cluster, app user, "live" database at all-but-newest migration'
mkdir -p "$work/sock" "$work/pgdata"; chown postgres "$work/sock" "$work/pgdata"
sudo -u postgres "$pgbin/initdb" -D "$work/pgdata" -U postgres --auth-local=peer --auth-host=scram-sha-256 >/dev/null
sudo -u postgres "$pgbin/pg_ctl" -D "$work/pgdata" -l "$work/sock/pg.log" -o "-p $port -k $work/sock -c listen_addresses=127.0.0.1 -c TimeZone=Etc/UTC" -w start >/dev/null
q postgres "CREATE ROLE evapp LOGIN PASSWORD 'pw'"; q postgres "CREATE DATABASE devevcmsnewdb OWNER evapp"
git clone -q "$src" "$work/vps2"; cp -r "$here/." "$work/vps2/scripts/deploy/"
cd "$work/vps2" || exit 1
git add scripts/deploy; git -c user.name=t -c user.email=t@t commit -qm 'test: current scripts' --allow-empty
ups=(db/migrations/*.up.sql); newest="$(basename "${ups[-1]}" .up.sql)"
base_branch="$(git branch --show-current)"; git checkout -q -b prev; git rm -q "db/migrations/${newest}".*.sql; git -c user.name=t -c user.email=t@t commit -qm prev
go build -o "$work/migrate-prev" ./cmd/migrate; git checkout -q -
go build -o "$work/migrate-new" ./cmd/migrate
live_url="postgres://evapp:pw@127.0.0.1:$port/devevcmsnewdb?sslmode=disable"
printf 'PORT=8080\nDATABASE_URL="%s"\n' "$live_url" >"$work/vps2/.env"
(cd /tmp && DATABASE_URL="$live_url" "$work/migrate-prev" -direction up) >/dev/null 2>&1 || { echo 'could not migrate live'; exit 1; }
q devevcmsnewdb "CREATE TABLE rehearsal_probe (id int); INSERT INTO rehearsal_probe SELECT generate_series(1, 500); ALTER TABLE rehearsal_probe OWNER TO evapp;"
live_ledger="$(q devevcmsnewdb 'SELECT count(*) FROM schema_migrations')"
echo "      live ledger: $live_ledger migrations; newest in source: $newest"
dump="$work/live.dump"; (cd /tmp && sudo -u postgres env PGHOST="$PGHOST" PGPORT=$port "$pgbin/pg_dump" -Fc -d devevcmsnewdb) >"$dump"
export REHEARSE_TEST_FAKE_FREE_KB=''

echo '1) normal cases'
run '--check reports only'                          0 'REHEARSAL_CHECK=DONE' --check
scratch_gone && ok '--check created nothing' || bad '--check left a scratch database'
grep -q 'host db=all user=all addr=127.0.0.1 auth=scram-sha-256' "$work/last.log" && grep -q 'disk: enough' "$work/last.log" \
  && ok '--check shows pg_hba rules and disk verdict' || { bad '--check output incomplete'; cat "$work/last.log"; }
run 'pending newest migration -> PASS (package dump)' 0 'REHEARSAL=PASS 1 migration' --dump "$dump" --migrate-bin "$work/migrate-new"
grep -q "${newest}.up.sql" "$work/last.log" && ok 'listed the pending migration' || bad 'pending migration not listed'
scratch_gone && ok 'scratch copy dropped after PASS' || bad 'scratch copy left behind'
[[ "$(q devevcmsnewdb 'SELECT count(*) FROM schema_migrations')" == "$live_ledger" ]] && ok 'live ledger untouched' || bad 'live ledger changed'
run 'PASS with its own dump (no --dump)'           0 'REHEARSAL=PASS 1 migration' --migrate-bin "$work/migrate-new"
[[ -z "$(ls -d /root/evcmsnew-rehearsal-dump.* 2>/dev/null)" ]] && ok 'own dump removed' || bad 'own dump left behind'
run 'target without new migrations -> NOT_NEEDED'  0 'REHEARSAL=NOT_NEEDED' --target prev --migrate-bin "$work/migrate-prev"

echo '2) failures leave the live database alone'
git checkout -q -b bad
printf 'SELECT 1/0;\n' >db/migrations/999998_rehearsal_test_fails.up.sql; printf 'SELECT 1;\n' >db/migrations/999998_rehearsal_test_fails.down.sql
git add db/migrations; git -c user.name=t -c user.email=t@t commit -qm bad; go build -o "$work/migrate-bad" ./cmd/migrate
run 'failing migration -> FAIL'                      1 'REHEARSAL=FAIL (the migrate tool failed' --dump "$dump" --migrate-bin "$work/migrate-bad" --target bad
scratch_gone && ok 'scratch dropped after FAIL' || bad 'scratch left after FAIL'
[[ "$(q devevcmsnewdb 'SELECT count(*) FROM schema_migrations')" == "$live_ledger" ]] && ok 'live ledger untouched after FAIL' || bad 'live ledger changed after FAIL'
git checkout -q -b backfill "$(git rev-parse bad~1)"
printf 'INSERT INTO rehearsal_probe VALUES (0);\n' >db/migrations/999998_rehearsal_test_backfill.up.sql; printf 'SELECT 1;\n' >db/migrations/999998_rehearsal_test_backfill.down.sql
git add db/migrations; git -c user.name=t -c user.email=t@t commit -qm backfill; go build -o "$work/migrate-backfill" ./cmd/migrate
run 'unexpected row change -> FAIL'                  1 'REHEARSAL=FAIL (1 existing table' --dump "$dump" --migrate-bin "$work/migrate-backfill" --target backfill
grep -q 'public.rehearsal_probe: 500 -> 501' "$work/last.log" && ok 'names the table and counts' || bad 'row change not reported'
run 'declared backfill (--allow-row-changes) -> PASS' 0 'REHEARSAL=PASS 2 migration' --dump "$dump" --migrate-bin "$work/migrate-backfill" --target backfill --allow-row-changes rehearsal_probe
git checkout -q "$base_branch"

echo '3) refusals (nothing created)'
q postgres "CREATE DATABASE devevcmsnewdb_rehearsal"
run 'foreign database with the scratch name -> REFUSED' 3 'REHEARSAL=REFUSED' --dump "$dump" --migrate-bin "$work/migrate-new"
q postgres "COMMENT ON DATABASE devevcmsnewdb_rehearsal IS 'transev migration rehearsal scratch copy; safe to drop'"
run 'leftover scratch from an interrupted run -> dropped, PASS' 0 'REHEARSAL=PASS' --dump "$dump" --migrate-bin "$work/migrate-new"
scratch_gone && ok 'leftover cleaned up' || bad 'leftover remains'
printf 'DATABASE_URL=postgres://evapp:pw@127.0.0.1:%s/otherdb\n' $port >"$work/other.env"
run '.env points at another database -> REFUSED'   3 'REHEARSAL=REFUSED' --dump "$dump" --migrate-bin "$work/migrate-new" --env-file "$work/other.env"
printf 'DATABASE_URL=host=127.0.0.1 port=%s user=evapp password=pw dbname=devevcmsnewdb sslmode=disable\n' $port >"$work/kw.env"
run 'keyword-style DATABASE_URL -> PASS'             0 'REHEARSAL=PASS' --dump "$dump" --migrate-bin "$work/migrate-new" --env-file "$work/kw.env"
run 'missing migrate tool -> REFUSED'                3 'REHEARSAL=REFUSED' --dump "$dump" --migrate-bin "$work/nope"
mkdir -p "$work/tiny"; mount -t tmpfs -o size=256m tmpfs "$work/tiny" 2>/dev/null && {
  sudo -u postgres "$pgbin/pg_ctl" -D "$work/pgdata" -m fast -w stop >/dev/null
  cp -a "$work/pgdata" "$work/tiny/pgdata"
  sudo -u postgres "$pgbin/pg_ctl" -D "$work/tiny/pgdata" -l "$work/sock/pg.log" -o "-p $port -k $work/sock -c listen_addresses=127.0.0.1" -w start >/dev/null
  run 'not enough disk (256 MB filesystem) -> REFUSED' 3 'REHEARSAL=REFUSED' --dump "$dump" --migrate-bin "$work/migrate-new"
  grep -q 'not enough free disk' "$work/last.log" && ok 'says why (disk)' || bad 'disk reason missing'
  sudo -u postgres "$pgbin/pg_ctl" -D "$work/tiny/pgdata" -m fast -w stop >/dev/null; umount "$work/tiny"
  sudo -u postgres "$pgbin/pg_ctl" -D "$work/pgdata" -l "$work/sock/pg.log" -o "-p $port -k $work/sock -c listen_addresses=127.0.0.1" -w start >/dev/null
} || echo '  SKIP  disk refusal (cannot mount tmpfs here)'

echo '4) interrupted mid-run'
bash "$work/vps2/scripts/deploy/rehearse-migrations.sh" --repo "$work/vps2" --dump "$dump" --migrate-bin "$work/migrate-new" >"$work/int.log" 2>&1 &
p=$!
for _ in $(seq 1 100); do grep -q 'dump:' "$work/int.log" && break; sleep 0.1; done
kill -TERM "$p"; wait "$p"; rc=$?
sleep 1
((rc != 0)) && scratch_gone && ok "TERM during the run -> exit $rc, scratch dropped" || { bad "TERM: exit $rc, scratch gone? $(scratch_gone && echo yes || echo no)"; tail -5 "$work/int.log"; }

echo
echo "Rehearsal self-test: ${pass} passed, ${failed} failed"
((failed == 0))
