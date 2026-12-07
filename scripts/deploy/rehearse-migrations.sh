#!/usr/bin/env bash
# Migration rehearsal on a COPY of VPS2's database. The live database is only read (pg_dump).
#
#   rehearse-migrations.sh --migrate-bin PATH [--dump FILE] [--target COMMIT] [--db NAME]
#                          [--repo DIR] [--env-file FILE] [--allow-row-changes t1,t2] [--check]
#
# What it does, in order (run as root on VPS2; deploy packages call it in "prepare", after they
# built the new migrate tool and took the hot dump, while the site keeps running):
#   1. lists the migrations in --target that the live database has not applied yet;
#      none -> "REHEARSAL=NOT_NEEDED" and exit 0 (nothing is created);
#   2. refuses unless free disk on the PostgreSQL data filesystem is at least
#      2 x live database size + 3 GiB;
#   3. creates a scratch database <db>_rehearsal (same owner as the live one), restores the dump
#      into it (--dump, or a fresh pg_dump of the live database), and counts every table's rows;
#   4. runs the NEW migrate tool against the scratch copy only, connecting as the app's own
#      database user (DATABASE_URL from --env-file with the database name swapped), and times it;
#   5. checks the scratch ledger gained exactly the pending migrations and that no existing
#      table's row count changed (except tables named in --allow-row-changes, for migrations
#      that backfill on purpose);
#   6. ALWAYS drops the scratch database (and its own dump, if it made one), pass or fail.
# --check only reports (sizes, free disk, pending migrations, pg_hba rules); it changes nothing.
#
# Exit codes: 0 PASS or NOT_NEEDED or --check done; 1 FAIL (migration failed, ledger wrong,
# unexpected row changes); 3 REFUSED before anything ran (disk, leftover scratch not ours, setup).
# Settings for the self-test only: PG_AS (default "sudo -u postgres"), PGHOST/PGPORT are passed
# to the PostgreSQL tools run as that user.
set -uo pipefail

repo=/root/ev-cms-backend-new
db=devevcmsnewdb
env_file=''
dump=''
migrate_bin=''
target=HEAD
allow_rows=''
check_only=no
while (($#)); do
  case "$1" in
  --repo) repo="$2"; shift 2 ;;
  --db) db="$2"; shift 2 ;;
  --env-file) env_file="$2"; shift 2 ;;
  --dump) dump="$2"; shift 2 ;;
  --migrate-bin) migrate_bin="$2"; shift 2 ;;
  --target) target="$2"; shift 2 ;;
  --allow-row-changes) allow_rows="$2"; shift 2 ;;
  --check) check_only=yes; shift ;;
  *) echo "unknown argument: $1" >&2; exit 3 ;;
  esac
done
[[ -n "$env_file" ]] || env_file="$repo/.env"
scratch="${db}_rehearsal"
marker='transev migration rehearsal scratch copy; safe to drop'
T0=$SECONDS
say() { echo "[rehearsal $(date -u +%H:%M:%SZ) +$((SECONDS - T0))s] $*"; }
refuse() { say "REFUSED: $*"; echo 'REHEARSAL=REFUSED (nothing was changed)'; exit 3; }
read -ra pg_as <<<"${PG_AS:-sudo -u postgres}"
pgenv=(env)
[[ -n "${PGHOST:-}" ]] && pgenv+=("PGHOST=$PGHOST")
[[ -n "${PGPORT:-}" ]] && pgenv+=("PGPORT=$PGPORT")
pgtool() { (cd /tmp && "${pg_as[@]}" "${pgenv[@]}" "$@"); }
q() { pgtool psql -XAtq -v ON_ERROR_STOP=1 -d "$1" -c "$2"; }
hb() { # label command... : run with a heartbeat every 20 s
  local label="$1"; shift
  "$@" & local p=$! s=$SECONDS
  while kill -0 "$p" 2>/dev/null; do
    sleep 2
    if (((SECONDS - s) >= 20 && (SECONDS - s) % 20 < 2)); then say "$label still running $(((SECONDS - s) / 60)):$(printf %02d $(((SECONDS - s) % 60)))"; fi
  done
  wait "$p"
}
counts() { # one "schema.table count" line per table, exact
  q "$1" "SELECT format('%I.%I', n.nspname, c.relname) || ' ' ||
            (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text
          FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
          WHERE c.relkind = 'r' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'
          ORDER BY 1"
}
human() { numfmt --to=iec --suffix=B "$1" 2>/dev/null || echo "${1} bytes"; }

# ---- 1. what is pending ------------------------------------------------------------------
cd "$repo" 2>/dev/null || refuse "no checkout at $repo"
target_sha="$(git rev-parse --verify -q "${target}^{commit}")" || refuse "unknown --target $target"
mapfile -t files < <(git ls-tree --name-only "$target_sha" db/migrations/ | sed 's#.*/##' | grep -E '^[0-9]{6}_.*\.up\.sql$' | sort)
((${#files[@]} > 0)) || refuse "commit ${target_sha:0:7} has no db/migrations/*.up.sql"
applied="$(q "$db" 'SELECT version FROM schema_migrations ORDER BY version')" || refuse "cannot read schema_migrations in $db"
pending=()
for f in "${files[@]}"; do grep -qxF "$f" <<<"$applied" || pending+=("$f"); done
live_count="$(grep -c . <<<"$applied")"
live_size="$(q "$db" "SELECT pg_database_size(current_database())")" || refuse 'cannot read database size'
data_dir="$(q "$db" 'SHOW data_directory')" || refuse 'cannot read data_directory'
free_kb="$(df -Pk "$data_dir" | awk 'NR==2{print $4}')"
need_kb=$((2 * live_size / 1024 + 3 * 1024 * 1024))
say "live database $db: $(human "$live_size"), ledger $live_count migrations, latest $(tail -1 <<<"$applied")"
say "free disk at $data_dir: $(human $((free_kb * 1024))); rehearsal needs $(human $((need_kb * 1024))) (2 x database + 3 GiB)"
say "commit ${target_sha:0:7} has ${#pending[@]} migration(s) the live database has not applied:"
for f in "${pending[@]}"; do echo "      $f"; done

if [[ "$check_only" == yes ]]; then
  say "pg_hba rules (how the app user may connect; the copy is named $scratch):"
  q "$db" "SELECT coalesce(type,'') || ' db=' || array_to_string(database, ',') || ' user=' || array_to_string(user_name, ',') || ' addr=' || coalesce(address, '') || ' auth=' || coalesce(auth_method, '') || coalesce(' ERROR ' || error, '') FROM pg_hba_file_rules ORDER BY rule_number" | sed 's/^/      /'
  if [[ -f "$env_file" ]]; then say "app database URL in $env_file: found"; else say "app database URL: $env_file NOT FOUND"; fi
  if ((free_kb >= need_kb)); then say 'disk: enough for a rehearsal'; else say 'disk: NOT enough for a rehearsal'; fi
  echo 'REHEARSAL_CHECK=DONE (nothing was changed)'
  exit 0
fi
if ((${#pending[@]} == 0)); then
  say 'no new migrations, so there is nothing to rehearse'
  echo 'REHEARSAL=NOT_NEEDED'
  exit 0
fi

# ---- 2. preconditions --------------------------------------------------------------------
[[ -n "$migrate_bin" && -x "$migrate_bin" ]] || refuse "--migrate-bin must be the NEW migrate tool built from ${target_sha:0:7}"
migrate_bin="$(readlink -f "$migrate_bin")"
((free_kb >= need_kb)) || refuse "not enough free disk: $(human $((free_kb * 1024))) free, $(human $((need_kb * 1024))) needed"
[[ -f "$env_file" ]] || refuse "$env_file not found (needed for the app's database user)"
live_url="$(grep -E '^(export[[:space:]]+)?DATABASE_URL=' "$env_file" | tail -1 | sed -E 's/^(export[[:space:]]+)?DATABASE_URL=//; s/\r$//; s/^"(.*)"$/\1/; s/^'"'"'(.*)'"'"'$/\1/')"
[[ -n "$live_url" ]] || refuse "DATABASE_URL not found in $env_file"
scratch_url="$(python3 -I - "$live_url" "$db" "$scratch" <<'PY'
import re, sys, urllib.parse as u
url, live, new = sys.argv[1:4]
if "://" in url:
    p = u.urlsplit(url)
    if u.unquote(p.path.lstrip("/")) != live:
        sys.exit(2)
    print(u.urlunsplit(p._replace(path="/" + new)))
else:
    m = re.search(r"(^|\s)dbname=('?)([^'\s]+)\2", url)
    if not m or m.group(3) != live:
        sys.exit(2)
    print(url[:m.start(3)] + new + url[m.end(3):])
PY
)" || refuse "DATABASE_URL in $env_file does not point at database $db; not guessing"
[[ "$scratch_url" == *"$scratch"* && "$scratch" != "$db" ]] || refuse 'scratch URL check failed'
owner="$(q "$db" "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()")"
exists="$(q postgres "SELECT count(*) FROM pg_database WHERE datname = '$scratch'")"
if [[ "$exists" == 1 ]]; then
  [[ "$(q postgres "SELECT shobj_description(oid, 'pg_database') FROM pg_database WHERE datname = '$scratch'")" == "$marker" ]] \
    || refuse "database $scratch exists and was not made by this script; inspect it first"
  say "dropping a leftover scratch copy $scratch from an earlier interrupted run"
  q postgres "DROP DATABASE \"$scratch\" WITH (FORCE)" >/dev/null || refuse "cannot drop leftover $scratch"
fi

own_dump=''
cleanup() {
  if [[ "$(q postgres "SELECT count(*) FROM pg_database WHERE datname = '$scratch'" 2>/dev/null)" == 1 ]]; then
    if q postgres "DROP DATABASE \"$scratch\" WITH (FORCE)" >/dev/null; then say "scratch copy $scratch dropped"
    else say "WARNING: could not drop $scratch; drop it by hand: sudo -u postgres dropdb $scratch"; fi
  fi
  [[ -n "$own_dump" ]] && rm -rf "$own_dump"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP
finish() { # exit-code result-line : clean up first, so the result is the last line printed
  trap - EXIT; cleanup; echo "$2"; exit "$1"
}
fail() { say "FAIL: $*"; finish 1 "REHEARSAL=FAIL ($*). The live database was not touched."; }

# ---- 3. copy -----------------------------------------------------------------------------
if [[ -z "$dump" ]]; then
  own_dump="$(mktemp -d /root/evcmsnew-rehearsal-dump.XXXXXX 2>/dev/null || mktemp -d)"
  dump="$own_dump/live.dump"
  say "taking a dump of the live database (read-only, site keeps running)"
  hb 'pg_dump' bash -c "cd /tmp && $(printf '%q ' "${pg_as[@]}" "${pgenv[@]}") pg_dump -Fc -d $(printf '%q' "$db") > $(printf '%q' "$dump")" \
    || fail 'pg_dump failed'
fi
[[ -s "$dump" ]] || fail "dump $dump is missing or empty"
say "dump: $dump ($(human "$(stat -c %s "$dump")"))"
q postgres "CREATE DATABASE \"$scratch\" OWNER \"$owner\" TEMPLATE template0" >/dev/null || fail "cannot create $scratch"
q postgres "COMMENT ON DATABASE \"$scratch\" IS '$marker'" >/dev/null || fail 'cannot mark scratch database'
s=$SECONDS
# shellcheck disable=SC2329 # run through hb
restore_from() { pgtool pg_restore --exit-on-error --no-password -d "$scratch" <"$1"; }
hb 'restore' restore_from "$dump" || fail 'restoring the dump into the scratch copy failed'
say "restored into $scratch in $((SECONDS - s)) s ($(human "$(q "$scratch" 'SELECT pg_database_size(current_database())')"))"
before_ledger="$(q "$scratch" 'SELECT count(*) FROM schema_migrations')"
[[ "$before_ledger" == "$live_count" ]] || fail "copy ledger has $before_ledger migrations, live had $live_count"
before_rows="$(counts "$scratch")" || fail 'counting rows failed'
say "copy has $(grep -c . <<<"$before_rows") tables"

# ---- 4. migrate the copy -----------------------------------------------------------------
say "running the NEW migrate tool against the COPY ($scratch) as the app's database user"
s=$SECONDS
(cd /tmp && unset TEST_DATABASE_URL && export DATABASE_URL="$scratch_url" && hb 'migrate' "$migrate_bin" -direction up) 2>&1 | sed 's/^/      /'
rc="${PIPESTATUS[0]}"
took=$((SECONDS - s))
((rc == 0)) || fail "the migrate tool failed on the copy (exit $rc) after $took s"
say "migrations applied to the copy in $took s"

# ---- 5. checks ---------------------------------------------------------------------------
after_applied="$(q "$scratch" 'SELECT version FROM schema_migrations ORDER BY version')"
missing=()
for f in "${pending[@]}"; do grep -qxF "$f" <<<"$after_applied" || missing+=("$f"); done
((${#missing[@]} == 0)) || fail "copy ledger lacks: ${missing[*]}"
after_count="$(grep -c . <<<"$after_applied")"
((after_count == live_count + ${#pending[@]})) || fail "copy ledger has $after_count migrations, expected $((live_count + ${#pending[@]}))"
after_rows="$(counts "$scratch")" || fail 'counting rows failed'
changed=()
while read -r t n; do
  [[ -z "$t" || "$t" == public.schema_migrations ]] && continue # the ledger is checked above
  m="$(awk -v t="$t" '$1 == t {print $2}' <<<"$after_rows")"
  if [[ -z "$m" ]]; then changed+=("$t: dropped (had $n rows)")
  elif [[ "$m" != "$n" ]]; then
    if [[ ",$allow_rows," == *",${t#public.},"* || ",$allow_rows," == *",$t,"* ]]; then say "row count $t: $n -> $m (allowed)"
    else changed+=("$t: $n -> $m"); fi
  fi
done <<<"$before_rows"
new_tables="$(comm -13 <(cut -d' ' -f1 <<<"$before_rows" | sort) <(cut -d' ' -f1 <<<"$after_rows" | sort) | xargs)"
[[ -n "$new_tables" ]] && say "new tables: $new_tables"
if ((${#changed[@]} > 0)); then
  for c in "${changed[@]}"; do say "unexpected row change: $c"; done
  fail "${#changed[@]} existing table(s) changed row count (if a migration backfills on purpose, the deploy package lists them in --allow-row-changes)"
fi
[[ "$(q "$db" 'SELECT count(*) FROM schema_migrations')" == "$live_count" ]] || fail 'LIVE ledger changed during the rehearsal (someone else migrated?)'
say "ledger on the copy: $after_count migrations, latest $(tail -1 <<<"$after_applied"); every existing table kept its row count"
say "expected migration time during the real deploy: about $took s (plus stop, dump and start)"
finish 0 "REHEARSAL=PASS ${#pending[@]} migration(s) in ${took}s on a copy of $db ($(human "$live_size")). The live database was not touched."
