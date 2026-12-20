#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$(pg_config --bindir):$PATH"
work=$(mktemp -d "${TMPDIR:-$HOME/.cache}/trainsink.XXXXXXXX")
export PGHOST="$work" PGUSER=postgres PGDATABASE=trainmetrics PGPORT=5432
unset PGHOSTADDR PGSERVICE PGSERVICEFILE
cleanup() {
    if [[ -f "$work/pg/postmaster.pid" ]]; then
        pg_ctl -D "$work/pg" -m fast -w stop || return 1
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
initdb -D "$work/pg" -U postgres --auth-local=trust --auth-host=reject --locale=C -E UTF8
pg_ctl -D "$work/pg" -o "-k '$work' -h ''" -l "$work/server.log" -w start
createuser trainmetrics
createdb -O trainmetrics trainmetrics
psql -X -v ON_ERROR_STOP=1 -f internal/web/testdata/001.sql
export TRAINSINK_TEST_SOCKET="$work"
if [[ $# -eq 0 ]]; then
    set -- -race
fi
go test -count=1 "$@" ./...
