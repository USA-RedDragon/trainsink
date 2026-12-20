#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
unset TRAINSINK_TEST_SOCKET TRAINSINK_TEST_POSTGRES_DSN
password=$(openssl rand -hex 16)
container=$(docker run -d --rm -p 127.0.0.1::3306 \
    -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=experiments \
    -e MARIADB_USER=writer -e MARIADB_PASSWORD="$password" \
    mariadb:11.8@sha256:2b25eed044d8a905fc485627cd479a424b44561ae5f5a39b63cc3e89edbb20d8 \
    --innodb-data-file-path=ibdata1:12M:autoextend:max:512M --innodb-log-file-size=32M)
trap 'docker rm -f "$container" >/dev/null' EXIT
timeout 90 docker exec -e MYSQL_PWD="$password" "$container" \
    mariadb-admin --protocol=tcp -h127.0.0.1 -uwriter --wait=60 ping
address=$(docker port "$container" 3306/tcp)
export TRAINSINK_TEST_MYSQL_DSN="writer:$password@tcp($address)/experiments?parseTime=true"
if [[ $# -eq 0 ]]; then
    set -- -race
fi
go test -count=1 "$@" ./...