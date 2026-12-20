# trainsink

[![coverage](.github/badges/coverage.svg)](.github/workflows/test.yaml)

trainsink receives training metrics, evaluations and artifact metadata over HTTP and writes them to PostgreSQL for Grafana. It does not store model files.

Apply [the schema](internal/web/testdata/001.sql) to a `trainmetrics` database owned by the `trainmetrics` role, then apply [migration 002](migrations/002.sql) and [migration 003](migrations/003.sql) in order as the owner. Skip the initial schema if the tables already exist. The service never runs migrations.

Build with `go build .`. The `persistence.database.driver` setting defaults to `postgres`, the only driver currently implemented. Supply `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN` and `TRAINSINK_TOKENS` through a secret manager, then start `./trainsink`. Use `sslmode=verify-full` and point `sslrootcert` at the mounted database CA. The scratch image has no system CA bundle. Terminate HTTPS at a trusted reverse proxy and restrict access to probes and metrics.

See [DESIGN.md](DESIGN.md) for requests, retries and operational details.

## Configuration

Defaults are overridden by `config.yaml` (or `-c path.yaml`), then environment variables, then flags. See [the generated example](config.example.yaml). Do not put credentials on the command line.

<!-- configulator:begin -->

| Key                                         | Type           | Default    | Environment                                           | Flag                                          | Description                                                                     |
|---------------------------------------------|----------------|------------|-------------------------------------------------------|-----------------------------------------------|---------------------------------------------------------------------------------|
| `log-level`                                 | string         | `info`     | `TRAINSINK_LOG_LEVEL`                                 | `--log-level`                                 | Logging level: debug, info, warn or error                                       |
| `http.bind`                                 | string         | `::`       | `TRAINSINK_HTTP_BIND`                                 | `--http.bind`                                 | Listen address without brackets                                                 |
| `http.port`                                 | integer        | `8080`     | `TRAINSINK_HTTP_PORT`                                 | `-p`, `--http.port`                           | Listen port                                                                     |
| `persistence.database.driver`               | string         | `postgres` | `TRAINSINK_PERSISTENCE_DATABASE_DRIVER`               | `--persistence.database.driver`               | Database driver (postgres)                                                      |
| `persistence.database.postgres.dsn`         | string         |            | `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN`         | `--persistence.database.postgres.dsn`         | PostgreSQL connection string (required) (secret)                                |
| `persistence.database.postgres.require-tls` | boolean        | `true`     | `TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_REQUIRE_TLS` | `--persistence.database.postgres.require-tls` | Reject plaintext connections, including fallback hosts                          |
| `tokens`                                    | list of string |            | `TRAINSINK_TOKENS`                                    | `--tokens`                                    | Accepted bearer tokens (comma-separated in the environment) (required) (secret) |

<!-- configulator:end -->

## Development

Run `go generate ./...` after changing the config struct. Run `pre-commit run --all-files` to regenerate the configuration table and sample. Run `go test -race ./...` for unit tests and `scripts/test-postgres.sh` for integration tests with a disposable PostgreSQL instance. Run the script as a non-root user with PostgreSQL tools on the path.
