#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

if [[ ${1:-} == --help || $# -gt 3 ]]; then
  printf 'Usage: bash %s [CANDIDATE [CLASSIFIED_BASE [OLDER_BASE]]]\n' "$0"
  [[ ${1:-} == --help ]]
  exit
fi

fixture_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(git -C "$fixture_dir" rev-parse --show-toplevel)
candidate=$(git -C "$repo" rev-parse --verify --end-of-options "${1:-HEAD}^{commit}")
classified=$(git -C "$repo" rev-parse --verify --end-of-options "${2:-91804e660}^{commit}")
older=$(git -C "$repo" rev-parse --verify --end-of-options "${3:-c412a4846}^{commit}")
image=postgres:18.1-alpine3.23
temp_dir=${TMPDIR:-/tmp}
evidence=$(mktemp -d "${temp_dir%/}/omniflow-momo-upgrade.XXXXXX")
build=

cleanup() {
  local result=$?
  if [[ -s "$evidence/container.id" ]]; then
    docker logs "$(cat "$evidence/container.id")" > "$evidence/postgres.log" 2>&1 || true
    if ! docker rm --force --volumes "$(cat "$evidence/container.id")" >/dev/null; then
      result=1
    fi
    rm -f -- "$evidence/container.id"
  fi
  if [[ -n "$build" ]]; then rm -rf -- "$build"; fi
  printf 'Evidence: %s\n' "$evidence"
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
build=$(mktemp -d "$evidence/build.XXXXXX")

fail() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

build_runner() {
  local name=$1 ref=$2 source_dir="$build/$1-source" go_mod
  mkdir -p "$source_dir"
  git -C "$repo" archive "$ref" backend/migrations backend/internal/repository/migrations_runner.go | tar -xf - -C "$source_dir"
  cp "$fixture_dir/migrate.go" "$source_dir/backend/migrate.go"
  go_mod=$(git -C "$repo" show "$ref:backend/go.mod")
  printf '%s\n' "$go_mod" | awk '
    $1 == "module" { print $0 "\n\ngo 1.24"; module = 1 }
    $1 == "github.com/lib/pq" { print "\nrequire " $1 " " $2; driver = 1 }
    END { if (!module || !driver) exit 1 }
  ' > "$source_dir/backend/go.mod"
  git -C "$repo" show "$ref:backend/go.sum" | awk '$1 == "github.com/lib/pq"' > "$source_dir/backend/go.sum"
  (cd "$source_dir/backend" && GOWORK=off GOFLAGS= GOOS=linux GOARCH="$architecture" CGO_ENABLED=0 \
    go build -mod=readonly -o "$build/runners/$name" ./migrate.go)
}

printf 'Candidate: %s\nClassified baseline: %s\nOlder baseline: %s\n' "$candidate" "$classified" "$older" | tee "$evidence/revisions.txt"
for baseline in classified older; do
  ref=${!baseline}
  git -C "$repo" diff --name-status --no-renames "$ref" "$candidate" -- ':(glob)backend/migrations/*.sql' > "$evidence/$baseline.git-delta.tsv"
  if ! awk '$1 != "A" { print; bad = 1 } END { exit bad }' "$evidence/$baseline.git-delta.tsv"; then
    fail "candidate changes existing SQL migrations from $baseline"
  fi
done

if ! docker image inspect "$image" >/dev/null 2>&1; then
  docker pull "$image"
fi
docker image inspect "$image" --format '{{.Id}}' > "$evidence/postgres-image.txt"
architecture=$(docker image inspect "$image" --format '{{.Architecture}}')
mkdir "$build/runners"
for revision in candidate classified older; do build_runner "$revision" "${!revision}"; done

container=$(docker create --platform "linux/$architecture" --network none --cidfile "$evidence/container.id" \
  -e POSTGRES_USER=fixture -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=postgres "$image")
docker cp "$build/runners" "$container:/tmp/omniflow-runners"
docker start "$container" >/dev/null

psql_fixture() {
  local db=$1
  shift
  docker exec -i -e PGOPTIONS='-c TimeZone=UTC' "$container" \
    psql -X -qAt -F $'\t' -h 127.0.0.1 -U fixture -d "$db" -v ON_ERROR_STOP=1 "$@"
}

for ((attempt = 0; attempt < 60; attempt++)); do
  if psql_fixture postgres -c 'SELECT 1' >/dev/null 2>&1; then break; fi
  sleep 1
done
psql_fixture postgres -c 'SHOW server_version' | tee "$evidence/postgres-version.txt"

for revision in candidate classified older; do
  docker exec "$container" "/tmp/omniflow-runners/$revision" manifest > "$evidence/$revision.manifest.tsv"
done
awk -F '\t' '
  { split($1, parts, "_"); p = parts[1]; if (p ~ /^[0-9]+$/) { count[p]++; files[p] = files[p] " " $1 } }
  END { for (p in files) if (p >= 263 && count[p] > 1) print p ":" files[p] }
' "$evidence/candidate.manifest.tsv" | sort | tee "$evidence/reused-prefixes.txt"

ledger() {
  psql_fixture "$1" -c 'SELECT filename, checksum, applied_at FROM schema_migrations ORDER BY filename COLLATE "C"'
}

for baseline in classified older; do
  db="fixture_upgrade_$baseline"
  expected="$evidence/$baseline.manifest.tsv"
  omit_desktop_app=false
  if [[ $baseline == older ]]; then omit_desktop_app=true; fi
  psql_fixture postgres -c "CREATE DATABASE $db"
  docker exec "$container" "/tmp/omniflow-runners/$baseline" "$db"
  psql_fixture "$db" < "$fixture_dir/seed.sql"
  psql_fixture "$db" -v omit_desktop_app="$omit_desktop_app" \
    < "$fixture_dir/snapshot.sql" > "$evidence/$baseline.business-before.tsv"
  ledger "$db" > "$evidence/$baseline.ledger-before.tsv"
  cut -f1,2 "$evidence/$baseline.ledger-before.tsv" | diff -u "$expected" -

  docker exec "$container" /tmp/omniflow-runners/candidate "$db"
  ledger "$db" > "$evidence/$baseline.ledger-after.tsv"
  cut -f1,2 "$evidence/$baseline.ledger-after.tsv" | diff -u "$evidence/candidate.manifest.tsv" -
  if ! comm -23 "$evidence/$baseline.ledger-before.tsv" "$evidence/$baseline.ledger-after.tsv" | diff -u /dev/null -; then
    fail "$baseline: historical migration checksum or timestamp changed"
  fi
  comm -13 "$expected" "$evidence/candidate.manifest.tsv" > "$evidence/$baseline.additions.tsv"

  docker exec "$container" /tmp/omniflow-runners/candidate "$db"
  ledger "$db" > "$evidence/$baseline.ledger-restart.tsv"
  diff -u "$evidence/$baseline.ledger-after.tsv" "$evidence/$baseline.ledger-restart.tsv"
  psql_fixture "$db" -v omit_desktop_app="$omit_desktop_app" \
    < "$fixture_dir/snapshot.sql" > "$evidence/$baseline.business-after.tsv"
  diff -u "$evidence/$baseline.business-before.tsv" "$evidence/$baseline.business-after.tsv"
  psql_fixture "$db" < "$fixture_dir/check.sql"
  printf 'PASS %s: %d retained migrations, %d additions, %d identical business snapshots; restart unchanged\n' \
    "$baseline" "$(wc -l < "$expected")" "$(wc -l < "$evidence/$baseline.additions.tsv")" \
    "$(wc -l < "$evidence/$baseline.business-after.tsv")"
done
