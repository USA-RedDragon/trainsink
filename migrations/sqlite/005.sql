BEGIN;

CREATE TRIGGER metrics_no_update BEFORE UPDATE ON metrics
BEGIN SELECT RAISE(ABORT, 'metric names are permanent'); END;
CREATE TRIGGER metrics_no_delete BEFORE DELETE ON metrics
BEGIN SELECT RAISE(ABORT, 'metric names are permanent'); END;
CREATE TRIGGER metrics_no_replace BEFORE INSERT ON metrics
WHEN EXISTS (SELECT 1 FROM metrics WHERE id = NEW.id OR name = NEW.name)
BEGIN SELECT RAISE(ABORT, 'metric names are permanent'); END;

UPDATE schema_version SET version = 5 WHERE id = 1;
COMMIT;
