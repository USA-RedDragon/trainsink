BEGIN;

CREATE TABLE runs (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    lane TEXT NOT NULL,
    host TEXT,
    started DATETIME,
    params TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params)),
    tags TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(tags) AND json_type(tags) = 'array'),
    aim_hash TEXT UNIQUE,
    last_point_at DATETIME
);
CREATE INDEX runs_name ON runs(name);

CREATE TABLE metrics (
    id SMALLINT NOT NULL PRIMARY KEY CHECK (typeof(id) = 'integer' AND id BETWEEN -32768 AND 32767),
    name TEXT NOT NULL UNIQUE
);

CREATE TABLE points (
    run_id INTEGER NOT NULL REFERENCES runs(id),
    metric_id SMALLINT NOT NULL REFERENCES metrics(id),
    step INTEGER NOT NULL,
    value REAL NOT NULL,
    PRIMARY KEY (metric_id, run_id, step)
);

CREATE TABLE evals (
    run_id INTEGER NOT NULL REFERENCES runs(id),
    step INTEGER NOT NULL,
    opponent TEXT NOT NULL,
    mode TEXT NOT NULL,
    score REAL NOT NULL,
    lo REAL,
    hi REAL,
    games INTEGER,
    details TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(details)),
    PRIMARY KEY (run_id, step, opponent, mode)
);

CREATE TABLE artifacts (
    run_id INTEGER NOT NULL REFERENCES runs(id),
    step INTEGER NOT NULL,
    kind TEXT NOT NULL,
    uri TEXT NOT NULL,
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64 AND instr(sha256, char(0)) = 0 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    bytes INTEGER NOT NULL CHECK (typeof(bytes) = 'integer' AND bytes >= 0),
    created DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    meta TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(meta)),
    PRIMARY KEY (run_id, step, kind, uri),
    CONSTRAINT artifacts_uri_check CHECK (
        typeof(uri) = 'text' AND instr(uri, char(0)) = 0
        AND uri GLOB '[a-zA-Z]*:?*'
        AND substr(uri, 1, instr(uri, ':') - 1) NOT GLOB '*[^a-zA-Z0-9+.-]*'
        AND uri NOT GLOB '*[^]a-zA-Z0-9._~!$&''()*+,;=:@/%[-]*'
        -- Every percent sign must start a complete hex triplet.
        AND uri NOT GLOB '*%' AND uri NOT GLOB '*%?'
        AND uri NOT GLOB '*%[^a-fA-F0-9]*' AND uri NOT GLOB '*%?[^a-fA-F0-9]*'
        -- Reject userinfo only in the authority, not in paths.
        AND (substr(uri, instr(uri, ':') + 1, 2) <> '//'
            OR instr(substr(uri, instr(uri, ':') + 3), '@') = 0
            OR instr(substr(uri, instr(uri, ':') + 3), '@') > instr(substr(uri, instr(uri, ':') + 3) || '/', '/'))
    )
);

CREATE TABLE schema_version (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    version INTEGER NOT NULL
);
INSERT INTO schema_version (id, version) VALUES (1, 3);

COMMIT;
