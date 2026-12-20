# trainsink

[![coverage](https://raw.githubusercontent.com/USA-RedDragon/trainsink/main/.github/badges/coverage.svg)](https://github.com/USA-RedDragon/trainsink/actions)

trainsink is a self-hosted backend for GigaLearn training metrics, evaluations and artifacts. Any HTTP client can use it.

## Using with GigaLearn

The upcoming trainsink sink for GigaLearn will send one batch per iteration and upload checkpoints. Until then, use the HTTP API below.

## Quick start

Set your PostgreSQL connection string and generate a bearer token:

```sh
export TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN='postgres://writer:password@db.example.com/experiments?sslmode=require'
export TRAINSINK_TOKENS="$(openssl rand -hex 32)"
```

[Apply the migrations](#database) from the repository root, then start trainsink:

```sh
docker run --rm -d --name trainsink -p 127.0.0.1:8080:8080 \
  -e TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN \
  -e TRAINSINK_TOKENS \
  ghcr.io/usa-reddragon/trainsink:beta
```

Send a training step from the same shell:

<!-- docgen:code file=internal/web/testdata/quickstart.sh -->
```sh
curl -i http://localhost:8080/v1/batch \
  -H "Authorization: Bearer ${TRAINSINK_TOKENS}" \
  -H 'Content-Type: application/json' \
  --data-binary @- <<'JSON'
{"run":{"name":"quickstart"},"step":1,"metrics":{"loss":0.25}}
JSON
```
<!-- /docgen:code -->

Expect `200 OK` with an empty body. Repeating the request does not duplicate the point.

## API

Every POST requires a bearer token. Send one JSON object or an array of objects, up to <!-- docgen:const pkg=internal/web name=bodyLimitMiB -->`8`<!-- /docgen:const --> MiB per request.

| Method | Path | Input or purpose | Status |
| --- | --- | --- | --- |
| POST | <!-- docgen:const pkg=internal/web name=batchPath -->`/v1/batch`<!-- /docgen:const --> | Run, step, metrics and optional evaluations | 200, 400, 401, 409, 413, 503 |
| POST | <!-- docgen:const pkg=internal/web name=evalsPath -->`/v1/evals`<!-- /docgen:const --> | Run, step, opponent, mode and score | 200, 400, 401, 409, 413, 503 |
| POST | <!-- docgen:const pkg=internal/web name=artifactsPath -->`/v1/artifacts`<!-- /docgen:const --> | Run, step, kind, URI, SHA-256 and bytes | 200, 400, 401, 409, 413, 503 |
| GET | <!-- docgen:const pkg=internal/web name=healthPath -->`/healthz`<!-- /docgen:const --> | Process health | 200 |
| GET | <!-- docgen:const pkg=internal/web name=readyPath -->`/readyz`<!-- /docgen:const --> | Database readiness | 200, 503 |
| GET | <!-- docgen:const pkg=internal/web name=metricsPath -->`/metrics`<!-- /docgen:const --> | Prometheus metrics | 200, 500 |

See [request examples, retries and errors](DESIGN.md).

### HTTP

- trainsink serves plain HTTP. Terminate HTTPS upstream for remote access.
- The three GET endpoints do not require a token.

## Database

Set `TRAINSINK_PERSISTENCE_DATABASE_DRIVER` to `postgres` (default), `mysql` (MySQL or MariaDB), or `sqlite`. As the owner, apply the selected directory's numbered SQL files in order, once each. On upgrade, stop writers, back up the database and run only pending files. The server never runs migrations.

### PostgreSQL

```sh
for migration in migrations/postgres/*.sql; do
  psql "$TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN" -X -v ON_ERROR_STOP=1 -f "$migration" || break
done
```

TLS is required by default. `sslmode=require` encrypts the connection. To verify the server, mount a CA certificate at `/ca.pem` and use `sslmode=verify-full&sslrootcert=/ca.pem` in the DSN.

### MySQL or MariaDB

Use a Go MySQL DSN such as `writer:password@tcp(db.example.com:3306)/experiments?tls=true`. TLS is required by default. Use the same database in the client:

```sh
for migration in migrations/mysql/*.sql; do
  mysql -h db.example.com -u owner -p experiments < "$migration" || break
done
```

### SQLite

Set `TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH` to a file in a writable directory. Keep the database, WAL and shared memory files on local storage.

```sh
for migration in migrations/sqlite/*.sql; do
  sqlite3 -bail "$TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH" < "$migration" || break
done
```

## Configuration

Settings override defaults in this order: [YAML file](config.example.yaml), environment, command-line flags.

<!-- configulator:begin -->

| Key                                         | Type           | Default    | Environment                                           | Flag                                          | Description                                                                     |
|---------------------------------------------|----------------|------------|-------------------------------------------------------|-----------------------------------------------|---------------------------------------------------------------------------------|
| `log-level`                                 | string         | `info`     | `TRAINSINK_LOG_LEVEL`                                 | `--log-level`                                 | Logging level: debug, info, warn or error                                       |
| `http.bind`                                 | string         | `::`       | `TRAINSINK_HTTP_BIND`                                 | `--http.bind`                                 | Listen address without brackets                                                 |
| `http.port`                                 | integer        | `8080`     | `TRAINSINK_HTTP_PORT`                                 | `-p`, `--http.port`                           | Listen port                                                                     |
| `persistence.database.driver`               | string         | `postgres` | `TRAINSINK_PERSISTENCE_DATABASE_DRIVER`               | `--persistence.database.driver`               | Database driver (postgres, mysql or sqlite)                                     |
| `persistence.database.postgres.dsn`         | string         |            | `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN`         | `--persistence.database.postgres.dsn`         | PostgreSQL connection string (secret)                                           |
| `persistence.database.postgres.require-tls` | boolean        | `true`     | `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_REQUIRE_TLS` | `--persistence.database.postgres.require-tls` | Reject plaintext connections, including fallback hosts                          |
| `persistence.database.mysql.dsn`            | string         |            | `TRAINSINK_PERSISTENCE_DATABASE_MYSQL_DSN`            | `--persistence.database.mysql.dsn`            | MySQL connection string (secret)                                                |
| `persistence.database.mysql.require-tls`    | boolean        | `true`     | `TRAINSINK_PERSISTENCE_DATABASE_MYSQL_REQUIRE_TLS`    | `--persistence.database.mysql.require-tls`    | Reject plaintext connections and fallback to plaintext                          |
| `persistence.database.sqlite.path`          | string         |            | `TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH`          | `--persistence.database.sqlite.path`          | SQLite database file path                                                       |
| `tokens`                                    | list of string |            | `TRAINSINK_TOKENS`                                    | `--tokens`                                    | Accepted bearer tokens (comma-separated in the environment) (required) (secret) |

<!-- configulator:end -->

<details>
<summary>Command-line usage</summary>

<!-- docgen:usage cmd=. -->
```text
Usage:
  trainsink [flags]

Flags:
  -c, --config string                                            config file (default "config.yaml")
  -h, --help[=true|false]                                        help for trainsink
      --http.bind string                                         Listen address without brackets (default "::")
  -p, --http.port uint16                                         Listen port (default 8080)
      --log-level string                                         Logging level: debug, info, warn or error (default "info")
      --persistence.database.driver string                       Database driver (postgres, mysql or sqlite) (default "postgres")
      --persistence.database.mysql.dsn string                    MySQL connection string
      --persistence.database.mysql.require-tls[=true|false]      Reject plaintext connections and fallback to plaintext (default true)
      --persistence.database.postgres.dsn string                 PostgreSQL connection string
      --persistence.database.postgres.require-tls[=true|false]   Reject plaintext connections, including fallback hosts (default true)
      --persistence.database.sqlite.path string                  SQLite database file path
      --tokens strings                                           Accepted bearer tokens (comma-separated in the environment)
  -v, --version[=true|false]                                     version for trainsink
```
<!-- /docgen:usage -->

</details>

## Development

- Build with Go <!-- docgen:gomod field=go -->`1.27.2`<!-- /docgen:gomod -->: `go build .`.
- Run `go test -race ./...` for unit and in-process SQLite tests. Use `scripts/test-mysql.sh` with Docker for disposable MariaDB tests.
- Run `scripts/test-postgres.sh` as a non-root user with PostgreSQL tools installed. It creates a disposable database and replays the examples.
- After config changes, run `go generate ./...`. The configulator hooks update the table and sample.
- Regenerate marked documentation from source, then run `pre-commit run --all-files`. Do not edit generated sections by hand.

<!-- docgen:text text="go run github.com/USA-RedDragon/docgen@{docgen} update\ngo run github.com/USA-RedDragon/docgen@{docgen} check -diff" code=sh -->
```sh
go run github.com/USA-RedDragon/docgen@v0.2.9 update
go run github.com/USA-RedDragon/docgen@v0.2.9 check -diff
```
<!-- /docgen:text -->
