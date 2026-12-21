package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func testContention(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	trainers := 64
	if db.cfg.Persistence.Database.Driver == "sqlite" {
		trainers = 2
	}
	const metrics = 300
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range trainers {
		wg.Go(func() {
			fields := make([]string, metrics)
			for j := range fields {
				fields[j] = fmt.Sprintf(`"stress-%d":%d`, j, i*metrics+j)
			}
			data := fmt.Sprintf(`{"run":{"name":"stress-%d"},"step":%d,"metrics":{%s}}`, i, i, strings.Join(fields, ","))
			<-start
			if r := post(h, auth, data); r.Code != http.StatusOK {
				t.Errorf("trainer %d: HTTP %d: %s", i, r.Code, r.Body)
			}
			metadata := fmt.Sprintf(`{"run":{"name":"stress-%d","host":"client"},"step":%d,`, i, i)
			if r := request(h, evalsEndpoint, auth, metadata+`"name":"stress-eval","value":1}`); r.Code != http.StatusOK {
				t.Errorf("eval %d: %v", i, r)
			}
			artifact := metadata + `"kind":"stress-blob","bytes":10,"uri":"s3://objects/blob","sha256":"` + strings.Repeat("a", 64) + `"}`
			if r := request(h, "/v1/artifacts", auth, artifact); r.Code != http.StatusOK {
				t.Errorf("artifact %d: %v", i, r)
			}
		})
	}
	close(start)
	wg.Wait()
	check(t, db, `SELECT count(*) FROM evals WHERE name='stress-eval'`, trainers)
	check(t, db, `SELECT count(*) FROM artifacts WHERE kind='stress-blob'`, trainers)
	check(t, db, `SELECT count(*) FROM runs WHERE name LIKE 'stress-%' AND host='client' AND last_point_at IS NOT NULL`, trainers)
	rows, err := db.QueryContext(t.Context(), `SELECT runs.name, step, metrics.name, value FROM points JOIN runs ON runs.id=run_id JOIN metrics ON metrics.id=metric_id WHERE runs.name LIKE 'stress-%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var run, name string
		var step, value int
		if err = rows.Scan(&run, &step, &name, &value); err != nil {
			t.Fatal(err)
		}
		if step < 0 || step >= trainers || value < step*metrics || value >= (step+1)*metrics || run != fmt.Sprintf("stress-%d", step) || name != fmt.Sprintf("stress-%d", value%metrics) {
			t.Fatalf("unexpected point: %q %d %q %d", run, step, name, value)
		}
		count++
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != trainers*metrics {
		t.Fatalf("got %d points, want %d", count, trainers*metrics)
	}
}
