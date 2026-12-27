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

[Apply the migrations](#database) from the repository root. Create `uploads` and grant UID 65532 write access, then start trainsink:

```sh
docker run --rm -d --name trainsink -p 127.0.0.1:8080:8080 \
  -v "$PWD/uploads:/uploads" \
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

Every `/v1/` request requires a bearer token. For POST, send one JSON object or an array of objects, up to <!-- docgen:const pkg=internal/web name=bodyLimitMiB -->`8`<!-- /docgen:const --> MiB per request.

| Method | Path | Input or purpose | Status |
| --- | --- | --- | --- |
| POST | <!-- docgen:const pkg=internal/web name=batchPath -->`/v1/batch`<!-- /docgen:const --> | Run, step, metrics and optional evaluations | 200, 400, 401, 409, 413, 503 |
| POST | <!-- docgen:const pkg=internal/web name=evalsPath -->`/v1/evals`<!-- /docgen:const --> | Run, step, evaluation name and finite value | 200, 400, 401, 409, 413, 503 |
| POST | <!-- docgen:const pkg=internal/web name=artifactsPath -->`/v1/artifacts`<!-- /docgen:const --> | Run, step, kind, URI, SHA-256 and bytes | 200, 400, 401, 409, 413, 503 |
| PUT | `/v1/artifacts/{run}/{kind}/{step}/{name}` | Stream an immutable object | 200, 400, 401, 409, 413, 503 |
| GET | `/v1/artifacts/{run}/{kind}/{step}/{name}` | Stream a managed object | 200, 400, 401, 404, 503 |
| GET | <!-- docgen:const pkg=internal/web name=checkpointsPath -->`/v1/checkpoints/{run}`<!-- /docgen:const --> | List committed checkpoints for one run | 200, 400, 401, 404, 409, 503 |
| GET | <!-- docgen:const pkg=internal/web name=healthPath -->`/healthz`<!-- /docgen:const --> | Process health | 200 |
| GET | <!-- docgen:const pkg=internal/web name=readyPath -->`/readyz`<!-- /docgen:const --> | Database readiness | 200, 503 |
| GET | <!-- docgen:const pkg=internal/web name=metricsPath -->`/metrics`<!-- /docgen:const --> | Prometheus metrics (separate listener only) | 200, 500 |

See [request examples, retries and errors](DESIGN.md).

### HTTP

- Each listener opens one TCP socket. On dual-stack hosts the default `[::]` accepts IPv4 and IPv6. Use `127.0.0.1` or `[::1]` for loopback only. Bare IPv6 addresses are also accepted.
- trainsink serves plain HTTP. Terminate HTTPS upstream for remote access.
- Only `/healthz` and `/readyz` are unauthenticated on the API listener.
- Enable `metrics.enabled` for `/metrics` on port 9000 or `pprof.enabled` for `/debug/pprof/` on port 6060. Both are off by default. Neither listener authenticates requests. Bind them to a private address or restrict access with network policy. Trusted proxies affect client addresses in debug logs, not access control.

## Artifacts

To publish a checkpoint, upload its files first and `CHECKPOINT.json` last. `GET /v1/checkpoints/{run}` lists only steps with that marker in the configured bucket or directory. An unknown run returns `404`, an ambiguous name returns `409`, and a known run with no committed steps returns an empty `checkpoints` array.

The JSON response contains `run`, `run_id`, `group` (empty if unset), `aim_hash` (from the run column, then `params.aim_hash`, otherwise `null`) and `checkpoints` in ascending step order. Each checkpoint has a `step` and a `files` array sorted by `name`, including the marker. Use each wire `name` unchanged in `GET /v1/artifacts/{run}/checkpoint/{step}/{name}`. Verify the downloaded `bytes` and `sha256` against the listing. Listing reads the database without fetching the objects.

Use `PUT` and `GET` on `/v1/artifacts/{run}/{kind}/{step}/{name}` with one bearer token. These examples assume `TRAINSINK_TOKENS` contains a single token. Set `TRAINSINK_URL` for a remote server. The example creates two files in the current directory.

<!-- docgen:code file=internal/web/testdata/artifact-transfer.sh -->
```sh
url="${TRAINSINK_URL:-http://localhost:8080}/v1/artifacts/trial-1/checkpoint/2048/example.bin"
printf 'example checkpoint' > example.bin
curl --fail --silent --show-error -H "Authorization: Bearer ${TRAINSINK_TOKENS}" \
  -H "X-Content-SHA256: $(sha256sum example.bin | cut -d ' ' -f 1)" \
  --upload-file example.bin "$url"
curl --fail --silent --show-error -H "Authorization: Bearer ${TRAINSINK_TOKENS}" \
  --output restored.bin "$url"
cmp example.bin restored.bin
```
<!-- /docgen:code -->

The default driver stores objects under `uploads`. Mount a persistent directory writable by UID 65532 at `/uploads` in the container. To use S3, set `persistence.uploads.driver` to `s3` and select a dedicated bucket and region. The standard AWS credential chain is used unless you supply both keys. For a compatible service, set the endpoint and, if needed, path-style addressing. The service must honor conditional multipart completion. Mount trusted CA certificates for HTTPS in the scratch image.

Each S3 upload uses at most `concurrency` part buffers, including the one being filled. The default is one reusable 16 MiB buffer. Set `persistence.uploads.s3.concurrency` to `2` or higher to overlap reads and uploads when network latency warrants the extra memory. Set `persistence.uploads.s3.part-size` high enough to fit `persistence.uploads.max-bytes` in 10,000 parts.

You can stream without a content length. Repeating the same upload returns `200`; different bytes at that key return `409`. `POST /v1/artifacts` still registers metadata for objects managed elsewhere. See [storage and retry rules](DESIGN.md) and the [configuration table](#configuration).

### Upload a saved checkpoint

Set `TRAINSINK_URL` to the server base URL and inject `TRAINSINK_TOKEN` from a secret. Use HTTPS outside a trusted network. The command also accepts an explicit YAML file with `-c`; it does not load the server's `config.yaml` automatically.

```sh
trainsink upload-checkpoint --run trial --run-id 7 --step 42000 --dir /checkpoints/42000
```

Point `--dir` at a finished, read-only checkpoint. Every regular file under it is uploaded, including files outside the manifest. Remove unrelated files and staging directories first. Symlinks are rejected. The command checks `RUNNING_STATS.json` against the step and the counters in `CHECKPOINT.json`, checks the listed file sizes, and verifies the run name and numeric ID against the catalog before writing.

Files are streamed one at a time. Nested paths, names starting with `path-` and names outside the artifact alphabet become `path-` followed by the lowercase hex of the relative path bytes. Each PUT supplies a SHA-256 digest and is verified by downloading and hashing the stored bytes. `CHECKPOINT.json` is sent last. On failure, rerun with the same unchanged directory; conflicting objects are not overwritten.

## Database

Set `TRAINSINK_PERSISTENCE_DATABASE_DRIVER` to `postgres` (default), `mysql` (MySQL or MariaDB), or `sqlite`. As the owner, apply the selected directory's numbered SQL files in order, once each. On upgrade, stop writers, back up the database and run only pending files. The server never runs migrations.

### PostgreSQL

```sh
for migration in migrations/postgres/*.sql; do
  psql "$TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN" -X -v ON_ERROR_STOP=1 -f "$migration" || break
done
```

TLS is required by default. `sslmode=require` encrypts the connection. To verify the server, mount a CA certificate at `/ca.pem` and use `sslmode=verify-full&sslrootcert=/ca.pem` in the DSN.

Set `pool_max_conns` in the PostgreSQL DSN to budget connections across replicas. Without an explicit limit pgx uses the larger of four and the process-visible CPU count. Keep the cap times the peak replica count below the role's connection limit, including rolling updates. For example, with a CNPG role limited to 16 connections and two overlapping replicas, `pool_max_conns=7` leaves two connections free. Reduce it further if other clients share the role. Keep pgx's prepared statement cache enabled unless a proxy requires otherwise.

### MySQL or MariaDB

Use a Go MySQL DSN such as `writer:password@tcp(db.example.com:3306)/experiments?tls=true`. TLS is required by default. Use the same database in the client:

```sh
for migration in migrations/mysql/*.sql; do
  mysql -h db.example.com -u owner -p experiments < "$migration" || break
done
```

### SQLite

Set `TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH` to a file in a writable directory. Keep the database, WAL and shared memory files on local storage. Each server uses a single connection so writes queue before `BEGIN IMMEDIATE` instead of racing for the SQLite writer lock. Readiness shares this connection. Use PostgreSQL for concurrent writers across replicas.

```sh
for migration in migrations/sqlite/*.sql; do
  sqlite3 -bail "$TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH" < "$migration" || break
done
```

## Configuration

Settings override defaults in this order: [YAML file](config.example.yaml), environment, command-line flags.

<!-- configulator:begin -->

| Key                                         | Type           | Default       | Environment                                           | Flag                                          | Description                                                                     |
|---------------------------------------------|----------------|---------------|-------------------------------------------------------|-----------------------------------------------|---------------------------------------------------------------------------------|
| `log-level`                                 | string         | `info`        | `TRAINSINK_LOG_LEVEL`                                 | `--log-level`                                 | Logging level: debug, info, warn or error                                       |
| `http.drain-delay`                          | string         | `5s`          | `TRAINSINK_HTTP_DRAIN_DELAY`                          | `--http.drain-delay`                          | Keep serving after readiness fails during shutdown                              |
| `http.shutdown-timeout`                     | string         | `2m`          | `TRAINSINK_HTTP_SHUTDOWN_TIMEOUT`                     | `--http.shutdown-timeout`                     | Time allowed for in-flight requests after draining                              |
| `http.bind`                                 | string         | `[::]`        | `TRAINSINK_HTTP_BIND`                                 | `--http.bind`                                 | API listen address (IPv4 or IPv6)                                               |
| `http.port`                                 | integer        | `8080`        | `TRAINSINK_HTTP_PORT`                                 | `-p`, `--http.port`                           | Listen port                                                                     |
| `metrics.enabled`                           | boolean        | `false`       | `TRAINSINK_METRICS_ENABLED`                           | `--metrics.enabled`                           | Serve Prometheus metrics on a separate listener                                 |
| `metrics.bind`                              | string         | `[::]`        | `TRAINSINK_METRICS_BIND`                              | `--metrics.bind`                              | Metrics listen address                                                          |
| `metrics.port`                              | integer        | `9000`        | `TRAINSINK_METRICS_PORT`                              | `--metrics.port`                              | Metrics listen port                                                             |
| `metrics.trusted-proxies`                   | list of string |               | `TRAINSINK_METRICS_TRUSTED_PROXIES`                   | `--metrics.trusted-proxies`                   | Proxy IPs or CIDRs trusted for metrics client addresses                         |
| `pprof.enabled`                             | boolean        | `false`       | `TRAINSINK_PPROF_ENABLED`                             | `--pprof.enabled`                             | Serve Go profiles on a separate listener                                        |
| `pprof.bind`                                | string         | `[::]`        | `TRAINSINK_PPROF_BIND`                                | `--pprof.bind`                                | Profiling listen address                                                        |
| `pprof.port`                                | integer        | `6060`        | `TRAINSINK_PPROF_PORT`                                | `--pprof.port`                                | Profiling listen port                                                           |
| `pprof.trusted-proxies`                     | list of string |               | `TRAINSINK_PPROF_TRUSTED_PROXIES`                     | `--pprof.trusted-proxies`                     | Proxy IPs or CIDRs trusted for profiling client addresses                       |
| `persistence.database.driver`               | string         | `postgres`    | `TRAINSINK_PERSISTENCE_DATABASE_DRIVER`               | `--persistence.database.driver`               | Database driver (postgres, mysql or sqlite)                                     |
| `persistence.database.postgres.dsn`         | string         |               | `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN`         | `--persistence.database.postgres.dsn`         | PostgreSQL connection string (secret)                                           |
| `persistence.database.postgres.require-tls` | boolean        | `true`        | `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_REQUIRE_TLS` | `--persistence.database.postgres.require-tls` | Reject plaintext connections, including fallback hosts                          |
| `persistence.database.mysql.dsn`            | string         |               | `TRAINSINK_PERSISTENCE_DATABASE_MYSQL_DSN`            | `--persistence.database.mysql.dsn`            | MySQL connection string (secret)                                                |
| `persistence.database.mysql.require-tls`    | boolean        | `true`        | `TRAINSINK_PERSISTENCE_DATABASE_MYSQL_REQUIRE_TLS`    | `--persistence.database.mysql.require-tls`    | Reject plaintext connections and fallback to plaintext                          |
| `persistence.database.sqlite.path`          | string         |               | `TRAINSINK_PERSISTENCE_DATABASE_SQLITE_PATH`          | `--persistence.database.sqlite.path`          | SQLite database file path                                                       |
| `persistence.uploads.driver`                | string         | `filesystem`  | `TRAINSINK_PERSISTENCE_UPLOADS_DRIVER`                | `--persistence.uploads.driver`                | Upload storage driver (filesystem or s3)                                        |
| `persistence.uploads.filesystem.directory`  | string         | `uploads`     | `TRAINSINK_PERSISTENCE_UPLOADS_FILESYSTEM_DIRECTORY`  | `--persistence.uploads.filesystem.directory`  | Directory for uploaded files                                                    |
| `persistence.uploads.s3.endpoint`           | string         |               | `TRAINSINK_PERSISTENCE_UPLOADS_S3_ENDPOINT`           | `--persistence.uploads.s3.endpoint`           | Optional S3 endpoint URL                                                        |
| `persistence.uploads.s3.region`             | string         | `us-east-1`   | `TRAINSINK_PERSISTENCE_UPLOADS_S3_REGION`             | `--persistence.uploads.s3.region`             | S3 signing region                                                               |
| `persistence.uploads.s3.bucket`             | string         |               | `TRAINSINK_PERSISTENCE_UPLOADS_S3_BUCKET`             | `--persistence.uploads.s3.bucket`             | S3 bucket for uploads                                                           |
| `persistence.uploads.s3.path-style`         | boolean        | `false`       | `TRAINSINK_PERSISTENCE_UPLOADS_S3_PATH_STYLE`         | `--persistence.uploads.s3.path-style`         | Use path-style S3 addressing                                                    |
| `persistence.uploads.s3.access-key`         | string         |               | `TRAINSINK_PERSISTENCE_UPLOADS_S3_ACCESS_KEY`         | `--persistence.uploads.s3.access-key`         | Optional static S3 access key ID (secret)                                       |
| `persistence.uploads.s3.secret-key`         | string         |               | `TRAINSINK_PERSISTENCE_UPLOADS_S3_SECRET_KEY`         | `--persistence.uploads.s3.secret-key`         | Optional static S3 secret access key (secret)                                   |
| `persistence.uploads.s3.part-size`          | integer        | `16777216`    | `TRAINSINK_PERSISTENCE_UPLOADS_S3_PART_SIZE`          | `--persistence.uploads.s3.part-size`          | S3 multipart upload part size in bytes (5 MiB to 5 GiB)                         |
| `persistence.uploads.s3.concurrency`        | integer        | `1`           | `TRAINSINK_PERSISTENCE_UPLOADS_S3_CONCURRENCY`        | `--persistence.uploads.s3.concurrency`        | Maximum part buffers per S3 upload (1 to 32, 1 for serial uploads)              |
| `persistence.uploads.max-bytes`             | integer        | `10737418240` | `TRAINSINK_PERSISTENCE_UPLOADS_MAX_BYTES`             | `--persistence.uploads.max-bytes`             | Maximum bytes per upload                                                        |
| `tokens`                                    | list of string |               | `TRAINSINK_TOKENS`                                    | `--tokens`                                    | Accepted bearer tokens (comma-separated in the environment) (required) (secret) |

<!-- configulator:end -->

<details>
<summary>Command-line usage</summary>

<!-- docgen:usage cmd=. -->
```text
Usage:
  trainsink [flags]
  trainsink [command]

Available Commands:
  completion        Generate the autocompletion script for the specified shell
  help              Help about any command
  upload-checkpoint Upload and verify a checkpoint for an existing run

Flags:
  -c, --config string                                            config file (default "config.yaml")
  -h, --help[=true|false]                                        help for trainsink
      --http.bind string                                         API listen address (IPv4 or IPv6) (default "[::]")
      --http.drain-delay duration                                Keep serving after readiness fails during shutdown (default 5s)
  -p, --http.port uint16                                         Listen port (default 8080)
      --http.shutdown-timeout duration                           Time allowed for in-flight requests after draining (default 2m0s)
      --log-level string                                         Logging level: debug, info, warn or error (default "info")
      --metrics.bind string                                      Metrics listen address (default "[::]")
      --metrics.enabled[=true|false]                             Serve Prometheus metrics on a separate listener
      --metrics.port uint16                                      Metrics listen port (default 9000)
      --metrics.trusted-proxies strings                          Proxy IPs or CIDRs trusted for metrics client addresses
      --persistence.database.driver string                       Database driver (postgres, mysql or sqlite) (default "postgres")
      --persistence.database.mysql.dsn string                    MySQL connection string
      --persistence.database.mysql.require-tls[=true|false]      Reject plaintext connections and fallback to plaintext (default true)
      --persistence.database.postgres.dsn string                 PostgreSQL connection string
      --persistence.database.postgres.require-tls[=true|false]   Reject plaintext connections, including fallback hosts (default true)
      --persistence.database.sqlite.path string                  SQLite database file path
      --persistence.uploads.driver string                        Upload storage driver (filesystem or s3) (default "filesystem")
      --persistence.uploads.filesystem.directory string          Directory for uploaded files (default "uploads")
      --persistence.uploads.max-bytes int                        Maximum bytes per upload (default 10737418240)
      --persistence.uploads.s3.access-key string                 Optional static S3 access key ID
      --persistence.uploads.s3.bucket string                     S3 bucket for uploads
      --persistence.uploads.s3.concurrency int                   Maximum part buffers per S3 upload (1 to 32, 1 for serial uploads) (default 1)
      --persistence.uploads.s3.endpoint string                   Optional S3 endpoint URL
      --persistence.uploads.s3.part-size int                     S3 multipart upload part size in bytes (5 MiB to 5 GiB) (default 16777216)
      --persistence.uploads.s3.path-style[=true|false]           Use path-style S3 addressing
      --persistence.uploads.s3.region string                     S3 signing region (default "us-east-1")
      --persistence.uploads.s3.secret-key string                 Optional static S3 secret access key
      --pprof.bind string                                        Profiling listen address (default "[::]")
      --pprof.enabled[=true|false]                               Serve Go profiles on a separate listener
      --pprof.port uint16                                        Profiling listen port (default 6060)
      --pprof.trusted-proxies strings                            Proxy IPs or CIDRs trusted for profiling client addresses
      --tokens strings                                           Accepted bearer tokens (comma-separated in the environment)
  -v, --version[=true|false]                                     version for trainsink

Use "trainsink [command] --help" for more information about a command.
```
<!-- /docgen:usage -->

</details>

## Shutdown

On SIGTERM the readiness probe fails immediately. The server still handles requests for `http.drain-delay`, then waits up to `http.shutdown-timeout` for active transfers and writes. See [rolling updates](DESIGN.md#rolling-updates) for client retries and Kubernetes settings.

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
