# Writing to trainsink

trainsink is a self-hosted backend for GigaLearn training runs. Any HTTP client can write metrics, evaluations and artifacts.

## HTTP contract

Set `Content-Type: application/json` and send a bearer token in the `Authorization` header. Each POST accepts one object or a nonempty array of objects, up to <!-- docgen:const pkg=internal/web name=bodyLimitMiB -->`8`<!-- /docgen:const --> MiB per request. Each object needs a `run` with a nonblank `name` and an optional nonblank `group`, and an integer `step` that fits in a signed 64-bit value. Preserve the trainer's step without converting it to floating point.

POST <!-- docgen:const pkg=internal/web name=batchPath -->`/v1/batch`<!-- /docgen:const --> accepts metrics, evaluations, or both:

<!-- docgen:code file=internal/web/testdata/batch.json -->
```json
{
  "run": {
    "name": "trial-1",
    "group": "baseline",
    "host": "example.com",
    "params": {
      "seed": 42
    },
    "tags": [
      "baseline"
    ]
  },
  "step": 2048,
  "metrics": {
    "loss": 0.32,
    "samples_per_second": 5000
  },
  "evals": [
    {
      "name": "eval/holdout",
      "value": 0.6,
      "lo": 0.4,
      "hi": 0.8,
      "n": 10,
      "details": {
        "accepted": 6
      }
    }
  ]
}
```
<!-- /docgen:code -->

POST <!-- docgen:const pkg=internal/web name=evalsPath -->`/v1/evals`<!-- /docgen:const --> lets a separate evaluator submit a result. Use the same fields inside a batch: a nonblank `name`, a finite `value`, optional interval bounds `lo` and `hi`, an optional nonnegative sample count `n` and a `details` object. Send the full result when correcting it. Omitted bounds and sample count become null and omitted details become an empty object.

<!-- docgen:code file=internal/web/testdata/evals.json -->
```json
{
  "run": {
    "name": "trial-1",
    "group": "baseline"
  },
  "step": 2048,
  "name": "eval/holdout",
  "value": 0.6
}
```
<!-- /docgen:code -->

POST <!-- docgen:const pkg=internal/web name=artifactsPath -->`/v1/artifacts`<!-- /docgen:const --> registers metadata only. The trainer owns the storage credentials and the upload:

1. Compute the file's byte count and SHA-256 digest. Upload it to an immutable key with credentials scoped to read and write that location.
2. Read the object back from storage. Count the bytes and compute SHA-256 over the downloaded stream. Compare both with the local file. If either differs, stop and do not register the object.
3. Spool and POST the verified metadata. Use a durable URI, not a signed download link. `sha256` is lowercase hexadecimal, `bytes` is nonnegative and `meta` defaults to an empty object. If registration fails, retry the metadata request without uploading the file again.

The `uri` field accepts any absolute URI scheme, including `gs://bucket.example.com/a`, `https://example.com/a`, `file:///models/a` and `urn:example:asset`. Use a stable identifier without userinfo, query or fragment. Percent-encode reserved data. trainsink preserves the exact string as part of the key.

### Managed uploads

To let trainsink store the bytes, use `PUT /v1/artifacts/{run}/{kind}/{step}/{name}`. `GET` on the same path streams them back. Both require a bearer token. Use a dedicated directory or bucket: any accepted token can read every valid key there. A registered external URI is never fetched. The three text segments must be 1 to 255 ASCII letters, digits, underscores, hyphens or dots, with no leading dot. Use a canonical signed decimal step. Encoded separators, traversal and empty segments are invalid.

The server counts and hashes the incoming stream without requiring a content length. The configured byte limit applies to the stream itself. Send `X-Content-SHA256` as hexadecimal or `Digest: sha-256=<base64>` to require a match. A mismatch returns `400`; an oversized object returns `413`. Transfers have a one-hour deadline rather than the JSON timeouts below.

Filesystem uploads sync a temporary file in the destination directory and publish atomically without replacement. Linux uses a no-replace rename; other platforms use a hard link. S3 reads and hashes in order, uploads parts with bounded concurrency (one 16 MiB buffer per upload by default, at most 10,000 parts) and completes with `If-None-Match: *`. Failure or disconnect removes the temporary file or attempts an independent multipart abort. Configure an incomplete-upload lifecycle policy for crashes and network outages.

Only after publication does the server commit the URI, SHA-256 and length to the database. A database failure may leave a complete object without a row. Retry the same bytes to repair the registration. A matching existing object returns `200` without replacing it. Different bytes return `409`. Never use the external registration endpoint to modify managed keys.

<!-- docgen:code file=internal/web/testdata/artifacts.json -->
```json
{
  "run": {
    "name": "trial-1",
    "group": "baseline"
  },
  "step": 2048,
  "kind": "checkpoint",
  "uri": "s3://bucket.example.com/trial-1/2048.bin",
  "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "bytes": 1024,
  "meta": {
    "format": "bin"
  }
}
```
<!-- /docgen:code -->

All three endpoints return an empty body on success. This JSON fixture describes the expected HTTP status and body, not a JSON envelope sent on the wire:

<!-- docgen:code file=internal/web/testdata/response.json -->
```json
{"status": 200, "body": ""}
```
<!-- /docgen:code -->

## Delivery and storage

Spool one immutable batch per iteration to local disk before sending. Drain it in order. A `200` means the whole request committed in a single database transaction. Only then remove it from the spool. After a timeout, lost response or `503`, retry with exponential backoff and jitter. A lost acknowledgment can mean a successful commit. Replaying the same data is safe. Do not replay stale values over later corrections.

Apply the [database migrations](README.md#database) before starting the service. Upgrade with writers stopped and back up the database first. Migration 004 keeps existing groups and combines each old evaluation key into a slash-separated name. Resolve collisions before upgrading. The original key fields are retained in `details`.

Run names are global. One write sets `started`; later writes replace supplied `group`, `host` and `tags`, and merge `params` by top-level key. Omission preserves existing values. Send `tags: []` to clear them. Do not put secrets in metadata.

Metric names are permanent. Migration 005 rejects updates and deletes in the metric catalog. The server caches one set of name-to-ID mappings after a successful commit. Stop all replicas before restoring or replacing a database, and never disable the triggers under running writers. Use stable names, not per-step labels. The smallint catalog has only 32,767 positive IDs. trainsink rechecks for missing names under a lock before inserting them. Writes update only changed rows on `(metric_id, run_id, step)`, `(run_id, step, name)` and `(run_id, step, kind, uri)` respectively. Only new or changed points advance `runs.last_point_at`; a replay, evaluation or artifact does not signal training progress.

### Database transactions

The generated GORM Gen query package is built from Go structs, not a live database. Run `go generate ./...` after editing the models or SQL interfaces. Each request uses one transaction. PostgreSQL locks run names in sorted order. MySQL locks the singleton schema version row before reading data. SQLite uses an immediate transaction. The lock protects run creation and point comparisons. Comparing point values before the upsert counts each change once even when a driver reports two affected rows for an update.

Only PostgreSQL needs dynamic SQL in the generated interfaces: `LockName` takes the existing hashed run lock, `LockCatalog` serializes new metric registration, `SequenceFloor` reads the legacy identity high-water mark, `SyncSequence` calls the transactional restart helper, and `CurrentSchema` verifies the URI constraint, migration helper and catalog trigger. The store assigns explicit metric IDs after rechecking missing names. Restarting the sequence transactionally preserves the next ID even after a rollback. Grant the writer table read and write access, sequence read and use, and permission to execute the helper. Do not mix old and new writers.

MySQL uses byte-exact indexed keys. Limits in bytes are 2,048 for run and metric names, 2,049 for evaluation names, 512 for artifact kinds and 2,500 for URIs.

## Rolling updates

On SIGTERM or interrupt the API returns `503` from `/readyz` but continues accepting requests for `http.drain-delay` (default 5 seconds). Set the delay above the load balancer's endpoint propagation time. The API, metrics and profiling servers then stop accepting connections and shut down concurrently. An active request keeps its own context and has up to `http.shutdown-timeout` (default 2 minutes) to finish. At the deadline the server closes remaining connections and allows a bounded interval for temporary file cleanup and multipart aborts. A forced close can interrupt a response after commit. Retry the original batch or upload against a ready replica, never a reconstructed payload.

For Kubernetes, use at least two replicas, a rolling update with `maxUnavailable: 0` and `maxSurge: 1`, and a PodDisruptionBudget with `minAvailable: 1` for two replicas. Probe `/readyz` for readiness and `/healthz` for liveness. Let Kubernetes send SIGTERM directly to the process. No `preStop` sleep is needed. If a pre-stop hook is required, include its runtime in the grace period; it runs before SIGTERM. Set `terminationGracePeriodSeconds` above the hook, drain delay, shutdown timeout and cleanup allowance combined (for example, 180 seconds with the defaults and no hook).

Replicas must share the same database and object namespace. Use PostgreSQL or MySQL/MariaDB and a shared S3 bucket for multiple nodes. Do not put SQLite WAL files on a network filesystem or use separate local upload directories across replicas. Roll only schema-compatible versions; migration 004 requires a coordinated upgrade.

## Failures and monitoring

- `400`: fix the payload. Conflicting values for the same point in one request, unknown fields, duplicate JSON names, null metric values, NaN, infinity and numeric overflow are rejected, not skipped. Count nonfinite samples on the trainer and send the count as an ordinary metric.
- `401`: check the bearer token. Every configured token can write all runs. Rotate by temporarily accepting both tokens. The server compares fixed-length digests in constant time.
- `409`: the run name is ambiguous or too few metric IDs remain. Resolve the conflict before retrying.
- `413`: split the request. Preserve the original keys and values.
- `503`: check database connectivity, schema, permissions and catalog capacity. Keep unsent batches on disk.

### Timeouts

| Operation | Timeout |
| --- | --- |
| Read headers | <!-- docgen:const pkg=cmd name=headerTimeout -->`5s`<!-- /docgen:const --> |
| Read request | <!-- docgen:const pkg=cmd name=readTimeout -->`10s`<!-- /docgen:const --> |
| Write response | <!-- docgen:const pkg=cmd name=responseTimeout -->`35s`<!-- /docgen:const --> |
| Idle connection | <!-- docgen:const pkg=cmd name=idleTimeout -->`1m0s`<!-- /docgen:const --> |
| Readiness query | <!-- docgen:const pkg=internal/web name=readyTimeout -->`2s`<!-- /docgen:const --> |
| Store transaction | <!-- docgen:const pkg=internal/web name=writeTimeout -->`20s`<!-- /docgen:const --> |
| Forced-close cleanup allowance | <!-- docgen:const pkg=cmd name=cleanupTimeout -->`16s`<!-- /docgen:const --> |

GET <!-- docgen:const pkg=internal/web name=healthPath -->`/healthz`<!-- /docgen:const --> checks the process. GET <!-- docgen:const pkg=internal/web name=readyPath -->`/readyz`<!-- /docgen:const --> checks migration 005, including `runs.last_point_at` and the named evaluation fields. The optional metrics listener serves only GET <!-- docgen:const pkg=internal/web name=metricsPath -->`/metrics`<!-- /docgen:const -->. The profiling listener serves Go profiles at `/debug/pprof/` on a separate port. Both listeners are disabled by default. Configure trusted proxy addresses or networks separately; only their `X-Forwarded-For` hops contribute to the logged client address. Keep both listeners off public networks.

Prometheus metrics:

- <!-- docgen:const pkg=internal/web name=requestsMetric -->`trainsink_requests_total`<!-- /docgen:const -->: Ingestion requests by endpoint, status code and reason.
- <!-- docgen:const pkg=internal/web name=pointsMetric -->`trainsink_points_total`<!-- /docgen:const -->: Committed point inserts and corrections.
- <!-- docgen:const pkg=internal/web name=durationMetric -->`trainsink_request_duration_seconds`<!-- /docgen:const -->: Request latency histogram, including commit time.
