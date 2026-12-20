package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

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

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	socket := os.Getenv("TRAINSINK_TEST_SOCKET")
	if socket == "" {
		t.Skip("run scripts/test-postgres.sh for disposable PostgreSQL tests")
	}
	if !strings.HasPrefix(socket, "/") || !strings.HasPrefix(filepath.Base(socket), "trainsink.") {
		t.Fatal("expected a private test socket")
	}
	cfg, err := pgxpool.ParseConfig("user=writer dbname=experiments sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host = socket
	cfg.ConnConfig.Fallbacks = nil
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func check(t *testing.T, db *pgxpool.Pool, query string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Errorf("%s = %d, want %d", query, n, want)
	}
}

const iteration = `{"run":{"name":"trial","lane":"a","host":"example.com","params":{"seed":42},"tags":["small"]},"step":9007199254740993,"metrics":{"loss":1.25,"speed":50}}`

func send(t *testing.T, h http.Handler, body string) {
	t.Helper()
	if got := post(h, auth, body); got.Code != http.StatusOK {
		t.Fatalf("%d: %s", got.Code, got.Body)
	}
}

func TestPostgres(t *testing.T) {
	t.Parallel()
	db := database(t)
	h := web.New(store.NewPostgres(db), []string{token})
	if got := get(h, "/readyz"); got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), "last_point_at") {
		t.Error(got)
	}
	for _, path := range []string{"../../migrations/002.sql", "../../migrations/003.sql"} {
		migration, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(t.Context(), string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	if got := get(h, "/readyz"); got.Code != http.StatusOK {
		t.Error(got)
	}

	send(t, h, iteration)
	send(t, h, iteration)
	check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND lane='a' AND host='example.com' AND params->>'seed'='42' AND tags=ARRAY['small']`, 1)
	check(t, db, "SELECT count(*) FROM points", 2)
	check(t, db, "SELECT last_value FROM metrics_id_seq", 2)
	send(t, h, strings.Replace(iteration, "1.25", "2.5", 1))
	check(t, db, "SELECT count(*) FROM points WHERE value=2.5 AND step=9007199254740993", 1)
	testArray(t, h, db)
	testInvalid(t, h, db)
	testUpdates(t, h, db)
	testEvals(t, h, db)
	testArtifacts(t, h, db)
	testOperations(t, h, db)
	testExamples(t, h, db)
	testRollback(t, h, db)
}

func testArray(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	rows := make([]string, 1000)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"run":{"name":"trial","lane":"a"},"step":%d,"metrics":{"loss":0,"new":1}}`, i)
	}
	body := "[" + strings.Join(rows, ",") + "]"
	send(t, h, body)
	send(t, h, body)
	check(t, db, "SELECT count(*) FROM points", 2002)
	check(t, db, "SELECT last_value FROM metrics_id_seq", 3)
}

func testInvalid(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	for _, body := range []string{"[]", "null", iteration + iteration, "[" + iteration + "," + strings.Replace(iteration, "1.25", "5.25", 1) + "]", iteration + "," + iteration, strings.Replace(iteration, `"trial"`, `" "`, 1), strings.Replace(iteration, `"lane":"a"`, `"lane":""`, 1), strings.Replace(iteration, "1.25", "null", 1), strings.Replace(iteration, "1.25", "NaN", 1), strings.Replace(iteration, "1.25", "1e999", 1), strings.Replace(iteration, "1.25", `"Inf"`, 1), strings.Replace(iteration, "loss", "", 1), strings.Replace(iteration, "step", "other", 1), strings.Replace(iteration, "9007199254740993", "null", 1)} {
		if got := post(h, auth, body); got.Code != http.StatusBadRequest || got.Body.Len() == 0 {
			t.Errorf("invalid %s: %d", body, got.Code)
		}
	}
	if got := post(h, auth, iteration+strings.Repeat(" ", 8<<20)); got.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large payload: %d", got.Code)
	}
	check(t, db, "SELECT count(*) FROM runs", 1)
}

func testUpdates(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	send(t, h, `{"run":{"name":"trial","lane":"a","params":{"model":"small"},"tags":["updated"]},"step":2,"metrics":{"loss":1}}`)
	check(t, db, `SELECT count(*) FROM runs WHERE params='{"seed":42,"model":"small"}' AND tags=ARRAY['updated'] AND host='example.com'`, 1)
	results := make(chan int, 2)
	for i := range 2 {
		go func() {
			results <- post(h, auth, fmt.Sprintf(`{"run":{"name":"concurrent","lane":"a"},"step":%d,"metrics":{"reward":42}}`, i)).Code
		}()
	}
	for range 2 {
		if code := <-results; code != http.StatusOK {
			t.Errorf("concurrent: %d", code)
		}
	}
	check(t, db, `SELECT count(*) FROM runs WHERE name='concurrent'`, 1)
	check(t, db, `SELECT count(*) FROM points JOIN runs ON runs.id=run_id WHERE runs.name='concurrent'`, 2)
	check(t, db, "SELECT last_value FROM metrics_id_seq", 4)
}

func testEvals(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	const fields = `"opponent":"bot","mode":"solo","score":0.6,"lo":0.4,"hi":0.8,"games":10,"details":{"wins":6}`
	send(t, h, strings.TrimSuffix(iteration, "}")+`,"evals":[{`+fields+`}]}`)
	check(t, db, `SELECT count(*) FROM evals WHERE games=10 AND details->>'wins'='6' AND score=0.6`, 1)
	body := `{"run":{"name":"trial","lane":"a"},"step":9007199254740993,` + strings.Replace(fields, "0.6", "0.7", 1) + `}`
	for range 2 {
		if got := request(h, "/v1/evals", auth, body); got.Code != http.StatusOK {
			t.Fatalf("eval: %v", got)
		}
	}
	check(t, db, `SELECT count(*) FROM evals WHERE score=0.7`, 1)
	check(t, db, `SELECT count(*) FROM evals`, 1)
	if got := request(h, "/v1/evals", auth, strings.Replace(body, "0.7", "null", 1)); got.Code != http.StatusBadRequest {
		t.Error(got)
	}
}

func testArtifacts(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	const path = "/v1/artifacts"
	body := `{"run":{"name":"trial","lane":"a"},"step":7,"kind":"checkpoint","uri":"s3://example.com/a","sha256":"` + strings.Repeat("a", 64) + `","bytes":512,"meta":{"format":"bin"}}`
	for _, payload := range []string{body, body, strings.Replace(body, "512", "256", 1)} {
		if got := request(h, path, auth, payload); got.Code != http.StatusOK {
			t.Fatalf("artifact: %v", got)
		}
	}
	check(t, db, `SELECT count(*) FROM artifacts WHERE bytes=256 AND meta->>'format'='bin'`, 1)
	check(t, db, "SELECT count(*) FROM artifacts", 1)
	for _, invalid := range []string{strings.Replace(body, "512", "-1", 1), strings.Replace(body, "aaaa", "Z", 1)} {
		if got := request(h, path, auth, invalid); got.Code != http.StatusBadRequest {
			t.Error(got)
		}
	}
	testArtifactURIs(t, h, db, body)
}

func testArtifactURIs(t *testing.T, h http.Handler, db *pgxpool.Pool, body string) {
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
		_, err := db.Exec(t.Context(), `INSERT INTO artifacts(run_id,step,kind,uri,sha256,bytes)
 SELECT id,7,'direct',$1,repeat('a',64),512 FROM runs WHERE name='trial'`, uri)
		if want == http.StatusOK {
			if err != nil {
				t.Errorf("%s SQL: %v", uri, err)
			}
		} else if pg, ok := errors.AsType[*pgconn.PgError](err); !ok || pg.ConstraintName != "artifacts_uri_check" {
			t.Errorf("%s SQL: expected URI constraint, got %v", uri, err)
		}
	}
	check(t, db, "SELECT count(*) FROM artifacts WHERE kind='checkpoint'", len(valid)+1)
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
	return rr
}

func testOperations(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	if got := get(h, "/healthz"); got.Code != http.StatusOK {
		t.Error(got)
	}
	send(t, h, strings.Replace(iteration, "1.25", "3.5", 1))
	check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND last_point_at IS NOT NULL`, 1)
	if _, err := db.Exec(t.Context(), `UPDATE runs SET last_point_at='2000-01-01'`); err != nil {
		t.Fatal(err)
	}
	send(t, h, strings.Replace(iteration, "1.25", "3.5", 1))
	check(t, db, `SELECT count(*) FROM runs WHERE name='trial' AND last_point_at='2000-01-01'`, 1)
	for _, path := range []string{"/v1/artifacts", "/v1/evals", batchEndpoint} {
		if got := request(h, path, "", iteration); got.Code != http.StatusUnauthorized {
			t.Error(got)
		}
	}
	text := get(h, "/metrics").Body.String()
	for _, want := range []string{"trainsink_points_total ", "trainsink_request_duration_seconds_count", `trainsink_requests_total{code="401",endpoint="batch",reason="auth"} 1`, `reason="bad_json"`, `reason="too_large"`, `reason="validation"`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func testRollback(t *testing.T, h http.Handler, db *pgxpool.Pool) {
	t.Helper()
	if _, err := db.Exec(t.Context(), `ALTER TABLE points ADD CONSTRAINT fail_commit CHECK (step <> -42)`); err != nil {
		t.Fatal(err)
	}
	row := strings.Replace(iteration, "trial", "rollback", 1)
	bad := strings.Replace(row, "9007199254740993", "-42", 1)
	if got := post(h, auth, "["+row+","+bad+"]"); got.Code != http.StatusServiceUnavailable {
		t.Error(got)
	}
	check(t, db, "SELECT count(*) FROM runs WHERE name='rollback'", 0)
	if _, err := db.Exec(t.Context(), `INSERT INTO runs(name,lane) VALUES ('trial','b')`); err != nil {
		t.Fatal(err)
	}
	if got := post(h, auth, iteration); got.Code != http.StatusConflict {
		t.Error(got)
	}
	if _, err := db.Exec(t.Context(), `SELECT setval('metrics_id_seq',32766)`); err != nil {
		t.Fatal(err)
	}
	if got := post(h, auth, `{"run":{"name":"full","lane":"a"},"step":1,"metrics":{"x":1,"y":1}}`); got.Code != http.StatusConflict {
		t.Errorf("catalog full: %v", got)
	}
	check(t, db, "SELECT last_value FROM metrics_id_seq", 32766)
}
