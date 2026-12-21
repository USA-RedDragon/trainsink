package web_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
)

const replayRuns = "runs"
const replayEvalTable = "evals"
const replayArtifactTable = "artifacts"
const replayArtifacts = "/v1/artifacts"

func testReplayWrites(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	if !db.postgres() {
		db.exec(t, `CREATE TABLE replay_updates (kind VARCHAR(16))`)
		for _, table := range []string{replayRuns, replayEvalTable, replayArtifactTable} {
			stmt := `CREATE TRIGGER count_` + table + ` AFTER UPDATE ON ` + table + ` FOR EACH ROW `
			insert := `INSERT INTO replay_updates VALUES ('` + table + `')`
			if db.cfg.Persistence.Database.Driver == config.DatabaseDriverSQLite {
				insert = `BEGIN ` + insert + `; END`
			}
			db.exec(t, stmt+insert)
		}
	}
	const key = `{"run":{"name":"replay","group":"g","host":"host","tags":["one"],"params":{"seed":1,"opt":{"a":1,"b":2}}},"step":-81,`
	const eval = key + `"name":"holdout","value":1,"details":{"opt":{"a":1,"b":2}}}`
	artifact := key + `"kind":"model","uri":"s3://bucket/item","sha256":"` + strings.Repeat("a", 64) + `","bytes":42,"meta":{"opt":{"a":1,"b":2}}}`
	for _, tc := range []struct{ table, path, body, changed string }{
		{replayRuns, evalsEndpoint, eval, strings.Replace(eval, `"seed":1`, `"seed":2`, 1)},
		{replayEvalTable, evalsEndpoint, eval, strings.Replace(eval, `"value":1`, `"value":1,"lo":0,"hi":1,"n":0`, 1)},
		{replayArtifactTable, replayArtifacts, artifact, strings.Replace(artifact, `"meta":{"opt":{"a":1,"b":2}}`, `"meta":{"opt":{"a":1,"b":3}}`, 1)},
	} {
		var last string
		reordered := strings.ReplaceAll(tc.body, `"a":1,"b":2`, `"b": 2.0, "a": 1e0`)
		for i, body := range []string{tc.body, tc.body, reordered, tc.changed, tc.changed, tc.body} {
			if i == 2 && !db.postgres() {
				switch tc.table {
				case replayArtifactTable:
					db.exec(t, `UPDATE artifacts SET meta='{"opt": {"b":2, "a":1}}' WHERE step=-81`)
				case replayEvalTable:
					db.exec(t, `UPDATE evals SET details='{"opt": {"b":2, "a":1}}' WHERE step=-81`)
				}
				last = replayVersion(t, db, tc.table)
			}
			if got := request(h, tc.path, auth, body); got.Code != http.StatusOK {
				t.Fatalf("%s: %v", tc.table, got)
			}
			current := replayVersion(t, db, tc.table)
			replay := i == 1 || i == 2 || i == 4
			if i > 0 && (current == last) != replay {
				t.Errorf("%s write %d: version %s -> %s, replay=%t", tc.table, i, last, current, replay)
			}
			last = current
		}
	}
	// Repeated keys are legal, but PostgreSQL cannot update a target twice
	// in one INSERT. Corrections must win in input order on every driver.
	for _, tc := range []struct{ path, first, last string }{
		{evalsEndpoint, eval, strings.Replace(eval, `"value":1`, `"value":2`, 1)},
		{replayArtifacts, artifact, strings.Replace(artifact, `"bytes":42`, `"bytes":43`, 1)},
	} {
		body := "[" + tc.first + "," + tc.last + "," + tc.last + "]"
		if got := request(h, tc.path, auth, body); got.Code != http.StatusOK {
			t.Fatalf("%s repeated key: %v", tc.path, got)
		}
	}
	check(t, db, `SELECT count(*) FROM evals WHERE step=-81 AND value=2`, 1)
	check(t, db, `SELECT count(*) FROM artifacts WHERE step=-81 AND bytes=43`, 1)
	check(t, db, `SELECT count(*) FROM runs WHERE name='replay' AND last_point_at IS NULL`, 1)
	const metric = key + `"metrics":{"loss":1}}`
	send(t, h, metric)
	check(t, db, `SELECT count(*) FROM runs WHERE name='replay' AND last_point_at IS NOT NULL`, 1)
	db.exec(t, `UPDATE runs SET last_point_at='2000-01-01' WHERE name='replay'`)
	before := replayVersion(t, db, replayRuns)
	send(t, h, metric)
	if replayVersion(t, db, replayRuns) != before {
		t.Error("unchanged points and metadata rewrote the run")
	}
	send(t, h, strings.Replace(metric, `"loss":1`, `"loss":2`, 1))
	check(t, db, `SELECT count(*) FROM runs WHERE name='replay' AND last_point_at > '2000-01-01'`, 1)
}

func replayVersion(t *testing.T, db *testDB, table string) string {
	t.Helper()
	query := `SELECT count(*) FROM replay_updates WHERE kind='` + table + `'`
	if db.postgres() {
		query = `SELECT xmin::text FROM ` + table + ` WHERE step=-81`
		if table == replayRuns {
			query = `SELECT xmin::text FROM runs WHERE name='replay'`
		}
	}
	var s string
	if err := db.QueryRowContext(t.Context(), query).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}
