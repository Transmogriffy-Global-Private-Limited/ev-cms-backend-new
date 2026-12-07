#!/usr/bin/env bash
# Migration check on a brand-new, empty database inside a disposable PostgreSQL container:
#   1. apply every migration with cmd/migrate (as a fresh install would),
#   2. check that every embedded *.up.sql file is recorded in schema_migrations,
#   3. roll back ONLY the newest migration, check it is gone, and check the schema now equals
#      a second fresh database built with every migration EXCEPT the newest (so a down
#      migration that leaves something behind, or removes too much, fails),
#   4. apply it again and check the schema is identical to step 1.
#
#   PG_CONTAINER=<docker container id/name> PG_URL_BASE=postgresql://user:pw@host:port \
#     scripts/ci/migration-check.sh
#
# PG_URL_BASE has no database name; the script creates its own databases "ci_migration_check"
# and "ci_migration_prev" and drops them at the end.
# psql and pg_dump run INSIDE the container so their version always matches the server.
set -euo pipefail

: "${PG_CONTAINER:?set PG_CONTAINER to the PostgreSQL container id}"
: "${PG_URL_BASE:?set PG_URL_BASE, e.g. postgresql://postgres:pw@127.0.0.1:5432}"
db=ci_migration_check
prev_db=ci_migration_prev
pg_user="${PG_USER:-postgres}"
workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT

step() { echo; echo "---- [$((SECONDS))s] $* ----"; }
psql_in() { docker exec -i "$PG_CONTAINER" psql -X -v ON_ERROR_STOP=1 -U "$pg_user" "$@"; }
applied() { psql_in -d "${2:-$db}" -Atc 'SELECT version FROM schema_migrations ORDER BY version COLLATE "C"'; }
schema_dump() { docker exec "$PG_CONTAINER" pg_dump -U "$pg_user" -d "${1:-$db}" --schema-only --no-owner --no-privileges | grep -v '^\\restrict\|^\\unrestrict'; }

server="$(psql_in -d postgres -Atc 'SELECT version()')"
step "Server: ${server}"
psql_in -d postgres -qc "DROP DATABASE IF EXISTS $db" -c "CREATE DATABASE $db" \
  -c "DROP DATABASE IF EXISTS $prev_db" -c "CREATE DATABASE $prev_db"
echo "Created empty databases $db and $prev_db"

step 'Build cmd/migrate'
go build -o "$workdir/migrate" ./cmd/migrate
# cmd/migrate reads .env from its working directory; run it from an empty folder so only
# DATABASE_URL below is used.
migrate() { (cd "$workdir" && DATABASE_URL="${PG_URL_BASE}/${db}?sslmode=disable" ./migrate "$@"); }

# schema_migrations.version holds the up file name, e.g. 000093_cow_fixed_charging.up.sql
mapfile -t expected < <(find db/migrations -maxdepth 1 -name "*.up.sql" -printf "%f\n" | LC_ALL=C sort)
newest="${expected[-1]}"
echo "Embedded up migrations: ${#expected[@]} (newest: ${newest})"

step "Build a second cmd/migrate WITHOUT ${newest} (migrations are embedded in the binary)"
mkdir -p "$workdir/prev-src" "$workdir/prev-run"
cp -R go.mod go.sum db cmd src docs "$workdir/prev-src/"
rm -f "$workdir/prev-src/db/migrations/${newest%.up.sql}".*.sql
(cd "$workdir/prev-src" && go build -o "$workdir/migrate-prev" ./cmd/migrate)
echo "Built migrate-prev with $(find "$workdir/prev-src/db/migrations" -maxdepth 1 -name "*.up.sql" | wc -l) up migrations"

step 'Apply every migration to the empty database'
migrate -direction up
mapfile -t got < <(applied)
echo "schema_migrations rows: ${#got[@]}"
if ! diff -u <(printf '%s\n' "${expected[@]}") <(printf '%s\n' "${got[@]}"); then
  echo "::error::schema_migrations does not match the embedded up migrations (diff above: - missing, + unexpected)"
  exit 1
fi
echo "OK: all ${#expected[@]} migrations applied"
schema_dump >"$workdir/before.sql"

step "Roll back the newest migration (${newest})"
migrate -direction down
mapfile -t got_down < <(applied)
[[ ${#got_down[@]} -eq $((${#expected[@]} - 1)) ]] || { echo "::error::after rollback expected $((${#expected[@]} - 1)) rows, found ${#got_down[@]}"; exit 1; }
if printf '%s\n' "${got_down[@]}" | grep -qxF "${newest}"; then
  echo "::error::${newest} is still recorded after rollback"; exit 1
fi
echo "OK: ${newest} is no longer recorded"
schema_dump >"$workdir/after-down.sql"
(cd "$workdir/prev-run" && DATABASE_URL="${PG_URL_BASE}/${prev_db}?sslmode=disable" "$workdir/migrate-prev" -direction up)
schema_dump "$prev_db" >"$workdir/prev.sql"
if ! diff -u "$workdir/prev.sql" "$workdir/after-down.sql"; then
  echo "::error::after rolling back ${newest} the schema is NOT the same as a fresh database without it (diff above: - expected, + actual). The down migration leaves something behind or removes too much."
  exit 1
fi
echo "OK: schema after rollback equals a fresh database without ${newest}"

step "Apply ${newest} again"
migrate -direction up
mapfile -t got_again < <(applied)
if ! diff -u <(printf '%s\n' "${expected[@]}") <(printf '%s\n' "${got_again[@]}"); then
  echo "::error::after re-apply schema_migrations does not match the embedded up migrations"; exit 1
fi
schema_dump >"$workdir/after.sql"
if ! diff -u "$workdir/before.sql" "$workdir/after.sql"; then
  echo "::error::schema after down+up differs from the schema after the first up (diff above)"
  exit 1
fi
echo "OK: schema after down+up is identical ($(wc -l <"$workdir/after.sql") lines of DDL compared)"

psql_in -d postgres -qc "DROP DATABASE $db" -c "DROP DATABASE $prev_db"
step 'Migration check PASSED'
