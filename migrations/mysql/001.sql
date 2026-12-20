CREATE TABLE runs (
    id INT AUTO_INCREMENT PRIMARY KEY,
    name VARBINARY(2048) NOT NULL,
    lane TEXT NOT NULL,
    host TEXT,
    started DATETIME(6),
    params JSON NOT NULL DEFAULT (JSON_OBJECT()),
    tags JSON NOT NULL DEFAULT (JSON_ARRAY()) CHECK (JSON_TYPE(tags) = 'ARRAY'),
    aim_hash VARBINARY(2048) UNIQUE,
    last_point_at DATETIME(6),
    INDEX runs_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE metrics (
    id SMALLINT NOT NULL PRIMARY KEY,
    name VARBINARY(2048) NOT NULL UNIQUE
) ENGINE=InnoDB;

CREATE TABLE points (
    run_id INT NOT NULL,
    metric_id SMALLINT NOT NULL,
    step BIGINT NOT NULL,
    value DOUBLE NOT NULL,
    PRIMARY KEY (metric_id, run_id, step),
    FOREIGN KEY (run_id) REFERENCES runs(id),
    FOREIGN KEY (metric_id) REFERENCES metrics(id)
) ENGINE=InnoDB;

CREATE TABLE evals (
    run_id INT NOT NULL,
    step BIGINT NOT NULL,
    opponent VARBINARY(1024) NOT NULL,
    mode VARBINARY(1024) NOT NULL,
    score DOUBLE NOT NULL,
    lo DOUBLE,
    hi DOUBLE,
    games INT,
    details JSON NOT NULL DEFAULT (JSON_OBJECT()),
    PRIMARY KEY (run_id, step, opponent, mode),
    FOREIGN KEY (run_id) REFERENCES runs(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE artifacts (
    run_id INT NOT NULL,
    step BIGINT NOT NULL,
    kind VARBINARY(512) NOT NULL,
    uri VARBINARY(2500) NOT NULL,
    sha256 VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (sha256 REGEXP '^[0-9a-f]{64}$'),
    bytes BIGINT NOT NULL CHECK (bytes >= 0),
    created DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    meta JSON NOT NULL DEFAULT (JSON_OBJECT()),
    PRIMARY KEY (run_id, step, kind, uri),
    FOREIGN KEY (run_id) REFERENCES runs(id),
    CONSTRAINT artifacts_uri_check CHECK (
        CONVERT(uri USING utf8mb4) COLLATE utf8mb4_bin REGEXP '^[a-zA-Z][a-zA-Z0-9+.-]*:([a-zA-Z0-9._~!$&''()*+,;=:@/\\[\\]-]|%[a-fA-F0-9]{2})+\\z'
        AND CONVERT(uri USING utf8mb4) NOT REGEXP '^[^:]+://[^/]*@'
    )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE schema_version (
    id INT PRIMARY KEY CHECK (id = 1),
    version INT NOT NULL
) ENGINE=InnoDB;
INSERT INTO schema_version (id, version) VALUES (1, 3);
