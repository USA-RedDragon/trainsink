package web_test

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const evalsEndpoint = "/v1/evals"
const batchEndpoint = "/v1/batch"
const token = "second"
const auth = "Bearer " + token

func post(h http.Handler, header, body string) *httptest.ResponseRecorder {
	return request(h, batchEndpoint, header, body)
}

func request(h http.Handler, path, header, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Authorization", header)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, r)
	return rr
}

func TestAuth(t *testing.T) {
	t.Parallel()
	h := web.New(nil, []string{"first", token})
	for _, header := range []string{"", "Bearer ", "Bearer wrong", "Basic second", token} {
		if got := post(h, header, ""); got.Code != http.StatusUnauthorized || got.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%q: %v", header, got)
		}
	}
	for _, header := range []string{"Bearer first", auth} {
		if got := post(h, header, ""); got.Code != http.StatusBadRequest {
			t.Errorf("authorized request: %v", got)
		}
	}
}

type testDB struct {
	*sql.DB
	cfg        config.Config
	migrations *sql.DB
}

func postgresDSN(t *testing.T) string {
	t.Helper()
	socket := os.Getenv("TRAINSINK_TEST_SOCKET")
	if socket == "" {
		dsn := os.Getenv("TRAINSINK_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("run scripts/test-postgres.sh for disposable PostgreSQL tests")
		}
		return dsn
	}
	if !filepath.IsAbs(socket) || !strings.HasPrefix(filepath.Base(socket), "trainsink.") || strings.ContainsAny(socket, "'\\,") {
		t.Fatal("expected a private test socket")
	}
	return "user=writer dbname=experiments sslmode=disable host='" + socket + "'"
}

func openSQL(t *testing.T, driver, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func (db *testDB) openStore(t *testing.T) store.Store {
	t.Helper()
	st, err := store.New(&db.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

func (db *testDB) postgres() bool {
	return db.cfg.Persistence.Database.Driver == config.DatabaseDriverPostgres
}

func (db *testDB) exec(t *testing.T, stmt string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), stmt); err != nil {
		t.Fatal(err)
	}
}

func (db *testDB) migrate(t *testing.T, file string) {
	t.Helper()
	driver := db.cfg.Persistence.Database.Driver
	data, err := os.ReadFile(filepath.Join("../../migrations", string(driver), file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.migrations.ExecContext(t.Context(), string(data)); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}

func testMigrations(t *testing.T, db *testDB, st store.Store, h http.Handler) {
	t.Helper()
	missing := func() {
		t.Helper()
		if err := st.Ready(t.Context()); !errors.Is(err, store.ErrSchema) {
			t.Fatalf("expected missing schema, got %v", err)
		}
		if got := get(h, "/readyz"); got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), store.ErrSchema.Error()) {
			t.Error(got)
		}
	}
	missing()
	db.migrate(t, "001.sql")
	if db.postgres() {
		missing()
		db.migrate(t, "002.sql")
		db.migrate(t, "003.sql")
	}
	missing()
	db.exec(t, `INSERT INTO runs(name,lane) VALUES ('upgrade','baseline')`)
	legacy, err := db.QueryContext(t.Context(), `SELECT * FROM evals LIMIT 0`)
	if err != nil {
		t.Fatal(err)
	}
	columns, err := legacy.Columns()
	_ = legacy.Close()
	if err != nil || len(columns) != 9 {
		t.Fatalf("legacy evaluation columns: %v %v", columns, err)
	}
	db.exec(t, `INSERT INTO evals
 SELECT id,17,'eval','holdout',0.6,0.4,0.8,10,'{"accepted":6}' FROM runs WHERE name='upgrade'`)
	db.migrate(t, "004.sql")
	missing()
	if got := post(h, auth, iteration); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("write before catalog protection: %v", got)
	}
	db.migrate(t, "005.sql")
	if got := get(h, "/readyz"); got.Code != http.StatusOK {
		t.Fatal(got)
	}
	check(t, db, `SELECT count(*) FROM evals JOIN runs ON runs.id=run_id WHERE runs.name='upgrade' AND group_name='baseline'
 AND step=17 AND evals.name='eval/holdout' AND value=0.6 AND lo=0.4 AND hi=0.8 AND n=10`, 1)
	checkJSON(t, db, `SELECT details FROM evals WHERE step=17`, fmt.Sprintf(`{"accepted":6,%q:"holdout",%q:"eval"}`, columns[3], columns[2]))
	db.exec(t, `DELETE FROM evals WHERE run_id IN (SELECT id FROM runs WHERE name='upgrade')`)
	db.exec(t, `DELETE FROM runs WHERE name='upgrade'`)
}

func checkJSON(t *testing.T, db *testDB, query, want string) {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(t.Context(), query).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	got := jsontext.Value(raw)
	if err := got.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s = %s, want %s", query, got, want)
	}
}

func checkCatalog(t *testing.T, db *testDB, want int) {
	t.Helper()
	check(t, db, "SELECT count(*) FROM metrics", want)
	check(t, db, "SELECT max(id) FROM metrics", want)
	if db.postgres() {
		check(t, db, "SELECT last_value FROM metrics_id_seq", want)
	}
}

func check(t *testing.T, db *testDB, query string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Errorf("%s = %d, want %d", query, n, want)
	}
}

const iteration = `{"run":{"name":"trial","group":"a","host":"example.com","params":{"seed":42},"tags":["small"]},"step":9007199254740993,"metrics":{"loss":1.25,"speed":50}}`

func send(t *testing.T, h http.Handler, body string) {
	t.Helper()
	if got := post(h, auth, body); got.Code != http.StatusOK {
		t.Fatalf("%d: %s", got.Code, got.Body)
	}
}

func TestPostgres(t *testing.T) {
	t.Parallel()
	dsn := postgresDSN(t)
	db := &testDB{DB: openSQL(t, "pgx", dsn)}
	db.cfg.Persistence.Database.Driver = config.DatabaseDriverPostgres
	db.cfg.Persistence.Database.PostgresOptions = config.PostgresOptions{DSN: dsn, RequireTLS: false}
	testDatabase(t, db)
}

func TestMySQL(t *testing.T) {
	t.Parallel()
	dsn := os.Getenv("TRAINSINK_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("run scripts/test-mysql.sh for disposable MySQL tests")
	}
	opts, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	opts.MultiStatements = false
	dsn = opts.FormatDSN()
	opts.MultiStatements = true
	db := &testDB{DB: openSQL(t, "mysql", dsn), migrations: openSQL(t, "mysql", opts.FormatDSN())}
	db.cfg.Persistence.Database.Driver = config.DatabaseDriverMySQL
	db.cfg.Persistence.Database.MySQLOptions = config.MySQLOptions{DSN: dsn, RequireTLS: false}
	testDatabase(t, db)
}

func TestSQLite(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.db")
	db := &testDB{DB: openSQL(t, "sqlite", path)}
	db.SetMaxOpenConns(1)
	db.cfg.Persistence.Database.Driver = config.DatabaseDriverSQLite
	db.cfg.Persistence.Database.SQLiteOptions = config.SQLiteOptions{Path: path}
	testDatabase(t, db)
}

func testDatabase(t *testing.T, db *testDB) {
	t.Helper()
	if db.migrations == nil {
		db.migrations = db.DB
	}
	st := db.openStore(t)
	h := web.New(st, []string{token})
	testMigrations(t, db, st, h)
	var sample store.Iteration
	if err := json.Unmarshal([]byte(iteration), &sample); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Write(t.Context(), []store.Iteration{sample}); err != nil || n != 2 {
		t.Fatalf("initial JSON write: changed=%d err=%v", n, err)
	}
	if n, err := st.Write(t.Context(), []store.Iteration{sample}); err != nil || n != 0 {
		t.Fatalf("JSON replay: changed=%d err=%v", n, err)
	}
	send(t, h, iteration)
	send(t, h, iteration)
	if db.postgres() {
		check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND group_name='a' AND host='example.com' AND params->>'seed'='42' AND tags=ARRAY['small']`, 1)
	} else {
		check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND group_name='a' AND host='example.com'`, 1)
		checkJSON(t, db, `SELECT params FROM runs WHERE name='trial'`, `{"seed":42}`)
		checkJSON(t, db, `SELECT tags FROM runs WHERE name='trial'`, `["small"]`)
	}
	check(t, db, "SELECT count(*) FROM points", 2)
	checkCatalog(t, db, 2)
	send(t, h, strings.Replace(iteration, "1.25", "2.5", 1))
	check(t, db, "SELECT count(*) FROM points WHERE value=2.5 AND step=9007199254740993", 1)
	if db.postgres() {
		testPointReplay(t, db, st, sample)
	}
	testArray(t, h, db)
	testInvalid(t, h, db)
	testUpdates(t, h, db)
	testWriters(t, h, db)
	testEvals(t, h, db)
	testArtifacts(t, h, db)
	testOperations(t, h, db)
	testExamples(t, h, db)
	testUploadReplay(t, db, st)
	testContention(t, h, db)
	testRollback(t, h, db)
	testPermanentMetrics(t, db)
	testReplayWrites(t, h, db)
	testCheckpoints(t, db, st)
}

func testArray(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	rows := make([]string, 1000)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"run":{"name":"trial","group":"a"},"step":%d,"metrics":{"loss":0,"new":1}}`, i)
	}
	body := "[" + strings.Join(rows, ",") + "]"
	send(t, h, body)
	send(t, h, body)
	check(t, db, "SELECT count(*) FROM points", 2002)
	checkCatalog(t, db, 3)
}

func testInvalid(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	for _, body := range []string{"[]", "null", iteration + iteration, "[" + iteration + "," + strings.Replace(iteration, "1.25", "5.25", 1) + "]", iteration + "," + iteration, strings.Replace(iteration, `"trial"`, `" "`, 1), strings.Replace(iteration, `"group":"a"`, `"group":""`, 1), strings.Replace(iteration, "1.25", "null", 1), strings.Replace(iteration, "1.25", "NaN", 1), strings.Replace(iteration, "1.25", "1e999", 1), strings.Replace(iteration, "1.25", `"Inf"`, 1), strings.Replace(iteration, "loss", "", 1), strings.Replace(iteration, "step", "other", 1), strings.Replace(iteration, "9007199254740993", "null", 1)} {
		if got := post(h, auth, body); got.Code != http.StatusBadRequest || got.Body.Len() == 0 {
			t.Errorf("invalid %s: %d", body, got.Code)
		}
	}
	if got := post(h, auth, iteration+strings.Repeat(" ", 8<<20)); got.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large payload: %d", got.Code)
	}
	check(t, db, "SELECT count(*) FROM runs", 1)
}

func testUpdates(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	send(t, h, `{"run":{"name":"trial","group":"a","params":{"model":"small"},"tags":["updated"]},"step":2,"metrics":{"loss":1}}`)
	if db.postgres() {
		check(t, db, `SELECT count(*) FROM runs WHERE params='{"seed":42,"model":"small"}' AND tags=ARRAY['updated'] AND host='example.com'`, 1)
	} else {
		check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND host='example.com'`, 1)
		checkJSON(t, db, `SELECT params FROM runs WHERE name='trial'`, `{"model":"small","seed":42}`)
		checkJSON(t, db, `SELECT tags FROM runs WHERE name='trial'`, `["updated"]`)
	}
	results := make(chan int, 2)
	for i := range 2 {
		go func() {
			results <- post(h, auth, fmt.Sprintf(`{"run":{"name":"concurrent","group":"a"},"step":%d,"metrics":{"reward":42}}`, i)).Code
		}()
	}
	for range 2 {
		if code := <-results; code != http.StatusOK {
			t.Errorf("concurrent: %d", code)
		}
	}
	check(t, db, `SELECT count(*) FROM runs WHERE name='concurrent'`, 1)
	check(t, db, `SELECT count(*) FROM points JOIN runs ON runs.id=run_id WHERE runs.name='concurrent'`, 2)
	checkCatalog(t, db, 4)
}

func testWriters(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	other := web.New(db.openStore(t), []string{token})
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for i, writer := range []http.Handler{h, other} {
		go func() {
			body := fmt.Sprintf(`{"run":{"name":"writer-%[1]d"},"step":7,"metrics":{"shared":1,"unique-%[1]d":2}}`, i)
			<-start
			results <- post(writer, auth, body)
		}()
	}
	close(start)
	for range 2 {
		if got := <-results; got.Code != http.StatusOK {
			t.Errorf("independent writer: %d %s", got.Code, got.Body)
		}
	}
	checkCatalog(t, db, 7)
	for i := range 2 {
		check(t, db, fmt.Sprintf(`SELECT count(*) FROM points JOIN runs ON runs.id=run_id JOIN metrics ON metrics.id=metric_id
   WHERE runs.name='writer-%[1]d' AND group_name IS NULL AND step=7 AND
   ((metrics.name='shared' AND value=1) OR (metrics.name='unique-%[1]d' AND value=2))`, i), 2)
	}
}

func testEvals(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	const fields = `"name":"eval/holdout","value":0.6,"lo":0.4,"hi":0.8,"n":10,"details":{"accepted":6}`
	send(t, h, strings.TrimSuffix(iteration, "}")+`,"evals":[{`+fields+`}]}`)
	check(t, db, `SELECT count(*) FROM evals WHERE name='eval/holdout' AND step=9007199254740993 AND n=10 AND lo=0.4 AND hi=0.8 AND value=0.6`, 1)
	checkJSON(t, db, `SELECT details FROM evals WHERE name='eval/holdout'`, `{"accepted":6}`)
	const prefix = `{"run":{"name":"trial"},"step":9007199254740993,`
	body := prefix + strings.Replace(fields, "0.6", "0.7", 1) + `}`
	for range 2 {
		if got := request(h, evalsEndpoint, auth, body); got.Code != http.StatusOK {
			t.Fatalf("eval: %v", got)
		}
	}
	check(t, db, `SELECT count(*) FROM evals WHERE value=0.7`, 1)
	check(t, db, `SELECT count(*) FROM evals`, 1)
	if got := request(h, evalsEndpoint, auth, strings.Replace(body, "0.7", "null", 1)); got.Code != http.StatusBadRequest {
		t.Error(got)
	}
	if got := request(h, evalsEndpoint, auth, prefix+`"name":"eval/other","value":0}`); got.Code != http.StatusOK {
		t.Fatal(got)
	}
	check(t, db, `SELECT count(*) FROM evals WHERE name='eval/other' AND value=0 AND n IS NULL AND lo IS NULL AND hi IS NULL`, 1)
	check(t, db, `SELECT count(*) FROM evals`, 2)
	check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND group_name='a'`, 1)
}

func testArtifacts(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	const path = "/v1/artifacts"
	body := `{"run":{"name":"trial","group":"a"},"step":7,"kind":"checkpoint","uri":"s3://example.com/a","sha256":"` + strings.Repeat("a", 64) + `","bytes":512,"meta":{"format":"bin"}}`
	for _, payload := range []string{body, body, strings.Replace(body, "512", "256", 1)} {
		if got := request(h, path, auth, payload); got.Code != http.StatusOK {
			t.Fatalf("artifact: %v", got)
		}
	}
	checkJSON(t, db, `SELECT meta FROM artifacts WHERE bytes=256`, `{"format":"bin"}`)
	check(t, db, "SELECT count(*) FROM artifacts", 1)
	for _, invalid := range []string{strings.Replace(body, "512", "-1", 1), strings.Replace(body, "aaaa", "Z", 1)} {
		if got := request(h, path, auth, invalid); got.Code != http.StatusBadRequest {
			t.Error(got)
		}
	}
	testArtifactURIs(t, h, db, body)
}

func testArtifactURIs(t *testing.T, h http.Handler, db *testDB, body string) {
	t.Helper()
	valid := []string{"gs://example.com/a", "https://example.com/model%20A", "file:///models/a", "urn:example:asset", "custom+data.1://example.com/path@record", "DATA:abc%2Fxyz"}
	invalid := []string{"relative/path", "//example.com/a", "https://example.com/a?signature=temporary", "https://example.com/a#part", "https://user:pass@example.com/a", "https://user@example.com/a", "file:///a b", "urn:example:%xx", "1bad:xyz"}
	for _, uri := range append(valid, invalid...) {
		want := http.StatusOK
		if slices.Contains(invalid, uri) {
			want = http.StatusBadRequest
		}
		payload := strings.Replace(body, "s3://example.com/a", uri, 1)
		if got := request(h, "/v1/artifacts", auth, payload); got.Code != want {
			t.Errorf("%s HTTP %d, want %d", uri, got.Code, want)
		}
		stmt := `INSERT INTO artifacts(run_id,step,kind,uri,sha256,bytes) SELECT id,7,'direct',?,?,512 FROM runs WHERE name='trial'`
		if db.postgres() {
			stmt = strings.Replace(stmt, "?,?", "$1,$2", 1)
		}
		_, err := db.ExecContext(t.Context(), stmt, uri, strings.Repeat("a", 64))
		if want == http.StatusOK {
			if err != nil {
				t.Errorf("%s SQL: %v", uri, err)
			}
		} else if !db.uriViolation(err) {
			t.Errorf("%s SQL: expected URI constraint, got %v", uri, err)
		}
	}
	check(t, db, "SELECT count(*) FROM artifacts WHERE kind='checkpoint'", len(valid)+1)
}

func (db *testDB) uriViolation(err error) bool {
	const constraint = "artifacts_uri_check"
	if db.postgres() {
		pg, ok := errors.AsType[*pgconn.PgError](err)
		return ok && pg.ConstraintName == constraint
	}
	return err != nil && strings.Contains(err.Error(), constraint)
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
	return rr
}

func testOperations(t *testing.T, h *web.Handler, db *testDB) {
	t.Helper()
	if got := get(h, "/healthz"); got.Code != http.StatusOK {
		t.Error(got)
	}
	send(t, h, strings.Replace(iteration, "1.25", "3.5", 1))
	check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND last_point_at IS NOT NULL`, 1)
	db.exec(t, `UPDATE runs SET last_point_at='2000-01-01'`)
	send(t, h, strings.Replace(iteration, "1.25", "3.5", 1))
	check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND last_point_at='2000-01-01'`, 1)
	for _, path := range []string{"/v1/artifacts", evalsEndpoint, batchEndpoint} {
		if got := request(h, path, "", iteration); got.Code != http.StatusUnauthorized {
			t.Error(got)
		}
	}
	text := get(h.Metrics, "/metrics").Body.String()
	for _, want := range []string{"trainsink_points_total ", "trainsink_request_duration_seconds_count", `trainsink_requests_total{code="401",endpoint="batch",reason="auth"} 1`, `reason="bad_json"`, `reason="too_large"`, `reason="validation"`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func testRollback(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	if db.cfg.Persistence.Database.Driver == config.DatabaseDriverSQLite {
		db.exec(t, `CREATE TRIGGER fail_commit BEFORE INSERT ON points WHEN NEW.step=-42 BEGIN SELECT RAISE(ABORT,'fail_commit'); END`)
	} else {
		db.exec(t, `ALTER TABLE points ADD CONSTRAINT fail_commit CHECK (step <> -42)`)
	}
	row := strings.NewReplacer("trial", "rollback", "loss", "rollback_metric").Replace(iteration)
	bad := strings.Replace(row, "9007199254740993", "-42", 1)
	if got := post(h, auth, "["+row+","+bad+"]"); got.Code != http.StatusServiceUnavailable {
		t.Error(got)
	}
	check(t, db, "SELECT count(*) FROM runs WHERE name='rollback'", 0)
	check(t, db, `SELECT count(*) FROM metrics WHERE name='rollback_metric'`, 0)
	check(t, db, `SELECT count(*) FROM points WHERE step=-42`, 0)
	send(t, h, row)
	check(t, db, `SELECT count(*) FROM points JOIN metrics ON metrics.id=metric_id WHERE metrics.name='rollback_metric'`, 1)
	db.exec(t, `INSERT INTO runs(name,group_name) VALUES ('trial','b')`)
	if got := post(h, auth, iteration); got.Code != http.StatusConflict {
		t.Error(got)
	}
	if db.postgres() {
		db.exec(t, `SELECT setval('metrics_id_seq',32766)`)
	} else {
		db.exec(t, `INSERT INTO metrics(id,name) VALUES (32766,'boundary')`)
	}
	if got := post(h, auth, `{"run":{"name":"full","group":"a"},"step":1,"metrics":{"x":1,"y":1}}`); got.Code != http.StatusConflict {
		t.Errorf("catalog full: %v", got)
	}
	check(t, db, `SELECT count(*) FROM runs WHERE name='full'`, 0)
	check(t, db, `SELECT count(*) FROM metrics WHERE name IN ('x','y')`, 0)
	if db.postgres() {
		check(t, db, "SELECT last_value FROM metrics_id_seq", 32766)
	} else {
		check(t, db, "SELECT max(id) FROM metrics", 32766)
	}
}

func sqliteMigrations(t testing.TB) []string {
	t.Helper()
	files, err := filepath.Glob("../../migrations/sqlite/[0-9][0-9][0-9].sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("SQLite migrations: %v", err)
	}
	return files
}
