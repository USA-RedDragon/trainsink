CREATE TRIGGER metrics_no_update BEFORE UPDATE ON metrics FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'metric names are permanent';
CREATE TRIGGER metrics_no_delete BEFORE DELETE ON metrics FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'metric names are permanent';

UPDATE schema_version SET version = 5 WHERE id = 1;
