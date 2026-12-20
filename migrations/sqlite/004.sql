-- Rebuild runs without cascading changes to its referencing tables.
PRAGMA foreign_keys = OFF;
BEGIN;

CREATE TABLE runs_new (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    group_name TEXT,
    host TEXT,
    started DATETIME,
    params TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params)),
    tags TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(tags) AND json_type(tags) = 'array'),
    aim_hash TEXT UNIQUE,
    last_point_at DATETIME
);
INSERT INTO runs_new (id, name, group_name, host, started, params, tags, aim_hash, last_point_at)
SELECT id, name, lane, host, started, params, tags, aim_hash, last_point_at FROM runs;
DROP TABLE runs;
ALTER TABLE runs_new RENAME TO runs;
CREATE INDEX runs_name ON runs(name);

CREATE TABLE evals_new (
    run_id INTEGER NOT NULL REFERENCES runs(id),
    step INTEGER NOT NULL,
    name TEXT NOT NULL,
    value REAL NOT NULL,
    lo REAL,
    hi REAL,
    n INTEGER CHECK (n IS NULL OR (typeof(n) = 'integer' AND n BETWEEN 0 AND 2147483647)),
    details TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(details)),
    PRIMARY KEY (run_id, step, name)
);
INSERT INTO evals_new (run_id, step, name, value, lo, hi, n, details)
SELECT run_id, step, opponent || '/' || mode, score, lo, hi, games,
       json_set(details, '$.opponent', opponent, '$.mode', mode)
FROM evals;
DROP TABLE evals;
ALTER TABLE evals_new RENAME TO evals;

UPDATE schema_version SET version = 4 WHERE id = 1;
COMMIT;
PRAGMA foreign_keys = ON;
