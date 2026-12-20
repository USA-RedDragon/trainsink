# Writing to trainsink

## HTTP contract

Send `Content-Type: application/json` and `Authorization: Bearer <token>` over HTTPS. Each POST accepts one object or a nonempty array of objects, up to 8 MiB per request. Each object needs a `run` with a nonblank `name` and `lane`, and an integer `step` that fits in a signed 64-bit value. Preserve the trainer's step without converting it to floating point.

`POST /v1/batch` accepts metrics, evaluations, or both:

```json
{
  "run": {"name": "trial-1", "lane": "policy", "host": "example.com", "params": {"seed": 42}, "tags": ["baseline"]},
  "step": 2048,
  "metrics": {"loss": 0.32, "samples_per_second": 5000},
  "evals": [{"opponent": "baseline", "mode": "solo", "score": 0.6, "lo": 0.4, "hi": 0.8, "games": 10, "details": {"wins": 6}}]
}
```

`POST /v1/evals` lets a separate evaluator submit a result. Only `opponent`, `mode` and `score` are required beyond `run` and `step`. Send the full result when correcting it. Omitted bounds and game count become null and omitted details become an empty object.

```json
{"run":{"name":"trial-1","lane":"policy"},"step":2048,"opponent":"baseline","mode":"solo","score":0.6}
```

`POST /v1/artifacts` registers metadata only. The trainer owns the storage credentials and the upload:

1. Compute the file's byte count and SHA-256 digest. Upload it to an immutable key with credentials scoped to read and write that location.
2. Read the object back from storage. Count the bytes and compute SHA-256 over the downloaded stream. Compare both with the local file. If either differs, stop and do not register the object.
3. Spool and POST the verified metadata. Use a durable URI, not a signed download link. `sha256` is lowercase hexadecimal, `bytes` is nonnegative and `meta` defaults to an empty object. If registration fails, retry the metadata request without uploading the file again.

The `uri` field accepts any absolute URI scheme, including `gs://bucket.example.com/a`, `https://example.com/a`, `file:///models/a` and `urn:example:asset`. Use a stable identifier without userinfo, query or fragment. Percent-encode reserved data. trainsink preserves the exact string as part of the key.

Never give trainsink storage credentials. It neither receives file contents nor fetches objects.

```json
{"run":{"name":"trial-1","lane":"policy"},"step":2048,"kind":"checkpoint","uri":"s3://bucket.example.com/trial-1/2048.bin","sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","bytes":1024,"meta":{"format":"bin"}}
```

## Delivery and storage

Spool one immutable batch per iteration to local disk before sending. Drain it in order. A `200` means the whole request committed in a single PostgreSQL transaction. Only then remove it from the spool. After a timeout, lost response or `503`, retry with exponential backoff and jitter. A lost acknowledgment can mean a successful commit. Replaying the same data is safe. Do not replay stale values over later corrections.

The writer uses the [trainmetrics schema](internal/web/testdata/001.sql), [last-point migration](migrations/002.sql) and [artifact URI migration](migrations/003.sql). The database role needs read and write access, sequence read and use and permission to lock `metrics`. Run names are global. Because the schema has no unique constraint on `runs.name`, all competing creators must take the same transaction advisory lock on `hashtextextended(name,0)`. Writers lock names in sorted order. The first write records `started`; later writes update `lane`, replace supplied `host` and `tags`, and merge supplied `params` by top-level key. Send `tags: []` to clear them. Do not put secrets in metadata.

Metric names must be stable, not per-step labels. The smallint catalog has only 32,767 positive IDs. trainsink rechecks for missing names under a lock before inserting them. Writes update only changed rows on `(metric_id, run_id, step)`, `(run_id, step, opponent, mode)` and `(run_id, step, kind, uri)` respectively. Only new or changed points advance `runs.last_point_at`; a replay, evaluation or artifact does not signal training progress.

## Failures and monitoring

- `400`: fix the payload. Conflicting values for the same point in one request, unknown fields, duplicate JSON names, null metric values, NaN, infinity and numeric overflow are rejected, not skipped. Count nonfinite samples on the trainer and send the count as an ordinary metric.
- `401`: check the bearer token. Every configured token can write all runs. Rotate by temporarily accepting both tokens. The server compares fixed-length digests in constant time.
- `409`: the run name is ambiguous or too few metric IDs remain. Resolve the conflict before retrying.
- `413`: split the request. Preserve the original keys and values.
- `503`: check PostgreSQL connectivity, schema, permissions and catalog capacity. Keep unsent batches on disk.

`GET /healthz` checks the process. `GET /readyz` queries the database and checks `runs.last_point_at`. `GET /metrics` exposes `trainsink_requests_total` by endpoint, code and reason, `trainsink_points_total` for committed inserts and corrections, and the `trainsink_request_duration_seconds` histogram. These endpoints are unauthenticated. Restrict access at the network boundary.
