CREATE TABLE evals_new (
    run_id INT NOT NULL,
    step BIGINT NOT NULL,
    name VARBINARY(2049) NOT NULL,
    value DOUBLE NOT NULL,
    lo DOUBLE,
    hi DOUBLE,
    n INT CHECK (n >= 0),
    details JSON NOT NULL DEFAULT (JSON_OBJECT()),
    PRIMARY KEY (run_id, step, name),
    FOREIGN KEY (run_id) REFERENCES runs(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
INSERT INTO evals_new (run_id, step, name, value, lo, hi, n, details)
SELECT run_id, step, CONCAT(opponent, '/', mode), score, lo, hi, games,
       JSON_SET(details, '$.opponent', CONVERT(opponent USING utf8mb4), '$.mode', CONVERT(mode USING utf8mb4))
FROM evals;
RENAME TABLE evals TO evals_old, evals_new TO evals;
DROP TABLE evals_old;

ALTER TABLE runs CHANGE COLUMN lane group_name TEXT NULL;
UPDATE schema_version SET version = 4 WHERE id = 1;
