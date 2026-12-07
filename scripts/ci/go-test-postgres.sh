#!/usr/bin/env bash
# Runs the whole Go test suite against the disposable PostgreSQL in TEST_DATABASE_URL and
# fails if ANY test skipped because the database was missing, so a green run always means
# the PostgreSQL tests really ran.
#
#   TEST_DATABASE_URL=postgresql://... scripts/ci/go-test-postgres.sh [results.json]
#
# Output streams live as normal `go test` text. The raw `go test -json` stream is kept in
# results.json (default ./go-test-results.json) for upload when something fails.
set -euo pipefail

results="${1:-go-test-results.json}"
if [[ -z "${TEST_DATABASE_URL:-}" ]]; then
  echo "::error::TEST_DATABASE_URL is not set; refusing to run (PostgreSQL tests would be skipped)."
  exit 1
fi
command -v jq >/dev/null || { echo '::error::jq is required'; exit 1; }

echo "Go: $(go version)   TZ=${TZ:-<unset>}"
echo "Running: go test -p 1 -count=1 ./...   (packages run one at a time because they share one database)"
start=$SECONDS
set +e
go test -p 1 -count=1 -json ./... | tee "$results" | jq -rj --unbuffered 'select(.Action == "output") | .Output'
test_status=${PIPESTATUS[0]}
set -e
echo
echo "go test finished in $((SECONDS - start)) s with exit code ${test_status}"

status=0
if [[ $test_status -ne 0 ]]; then
  status=1
  echo '==== Failing tests ===='
  jq -r 'select(.Action == "fail") | if .Test then "FAIL \(.Package) \(.Test)" else "FAIL \(.Package) (package)" end' "$results" | sort -u
  echo '======================='
fi

# Every database test in this repo skips with a message that names TEST_DATABASE_URL.
# Flag a test when it ended as "skip" AND its output mentions TEST_DATABASE_URL.
skips=$(jq -rs '
  (map(select(.Action == "skip" and .Test) | "\(.Package) \(.Test)") | unique) as $skipped
  | map(select(.Action == "output" and .Test and (.Output | test("TEST_DATABASE_URL"))
               and ("\(.Package) \(.Test)" as $k | $skipped | index($k))))
  | .[] | "\(.Package) \(.Test): \(.Output | rtrimstr("\n") | ltrimstr(" "))"' "$results")
if [[ -n "$skips" ]]; then
  status=1
  echo '::error::Some PostgreSQL tests were SKIPPED for lack of a database. Treating the run as failed:'
  echo "$skips"
fi

passed=$(jq -r 'select(.Action == "pass" and .Test) | .Test' "$results" | wc -l)
failed=$(jq -r 'select(.Action == "fail" and .Test) | .Test' "$results" | wc -l)
skipped=$(jq -r 'select(.Action == "skip" and .Test) | .Test' "$results" | wc -l)
echo "Tests: ${passed} passed, ${failed} failed, ${skipped} skipped (skips not caused by the database are allowed)"
exit $status
