#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:?set TMPDIR to scratch space}/trainsink.XXXXXXXX")
export PGHOST="$work" PGUSER=postgres PGDATABASE=experiments
unset PGHOSTADDR PGSERVICE PGSERVICEFILE
export PGPORT=${LOAD_PORT:-55473}
cleanup() {
    if [[ -f "$work/pg/postmaster.pid" ]]; then
        pg_ctl -D "$work/pg" -m fast -w stop || return 1
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
initdb -D "$work/pg" -U postgres --auth-local=trust --auth-host=scram-sha-256 --locale=C -E UTF8 >/dev/null
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost -addext subjectAltName=IP:127.0.0.1 -keyout "$work/pg/server.key" -out "$work/pg/server.crt" 2>/dev/null
chmod 600 "$work/pg/server.key"
pg_ctl -D "$work/pg" -o "-k '$work' -h 127.0.0.1 -p $PGPORT -c ssl=on" -l "$work/server.log" -w start
password=$(openssl rand -hex 16)
psql -X -v ON_ERROR_STOP=1 -d postgres -c "CREATE ROLE writer LOGIN PASSWORD '$password'"
createdb -O writer experiments
export PGUSER=writer
for f in migrations/postgres/*.sql; do psql -Xq -v ON_ERROR_STOP=1 -f "$f"; done
export LOAD_DSN="host=127.0.0.1 port=$PGPORT dbname=experiments user=writer password=$password sslmode=verify-full sslrootcert=$work/pg/server.crt"
"$@"
