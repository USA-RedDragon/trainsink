#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$(pg_config --bindir):$PATH"
work=$(mktemp -d "${TMPDIR:-$HOME/.cache}/trainsink.XXXXXXXX")
export PGHOST="$work" PGUSER=postgres PGDATABASE=experiments PGPORT=5432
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
createuser writer
createdb -O writer experiments
export PGUSER=writer
unset TRAINSINK_TEST_POSTGRES_DSN TRAINSINK_TEST_MYSQL_DSN
export TRAINSINK_TEST_SOCKET="$work"
if [[ $# -eq 0 ]]; then
    set -- -race
fi
go test -count=1 "$@" ./...