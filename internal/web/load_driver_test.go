//go:build loadtest

package web_test

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

var (
	trainers   = flag.Int("trainers", 8, "number of independent runs")
	requests   = flag.Int("requests", 1000, "total arrivals, including backlog")
	offered    = flag.Float64("rate", 0, "aggregate requests/s, zero for closed loop")
	operation  = flag.String("operation", "batch", "batch, evals, artifacts, filesystem or s3")
	iterations = flag.Int("iterations", 1, "iterations per batch")
	size       = flag.Int64("bytes", 200000000, "bytes per object")
	part       = flag.Int64("part", 16<<20, "multipart bytes")
	inFlight   = flag.Int("parallel-parts", 1, "multipart concurrency")
	transport  = flag.String("transport", "keep", "keep, close or h2c")
)

func arrival(start time.Time, i int, rate float64) time.Time {
	return start.Add(time.Duration(float64(i) * float64(time.Second) / rate))
}
func percentile(d []time.Duration, p float64) float64 {
	return float64(d[int(math.Ceil(float64(len(d))*p/100))-1]) / float64(time.Millisecond)
}

func loadStore(t *testing.T) store.Store {
	t.Helper()
	db := &testDB{}
	cfg := &db.cfg.Persistence.Database
	if dsn := os.Getenv("LOAD_DSN"); dsn != "" {
		cfg.Driver = config.DatabaseDriverPostgres
		cfg.PostgresOptions = config.PostgresOptions{DSN: dsn, RequireTLS: true}
	} else {
		cfg.Driver = config.DatabaseDriverSQLite
		cfg.SQLiteOptions.Path = filepath.Join(t.TempDir(), "load.db")
		db.migrations = openSQL(t, "sqlite", cfg.SQLiteOptions.Path)
		db.migrate(t, "001.sql")
		db.migrate(t, "004.sql")
	}
	st := db.openStore(t)
	if err := st.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	return st
}

func loadClient(t *testing.T, objects storage.Storage) (*http.Client, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(web.NewWithStorage(loadStore(t), []string{token}, objects))
	tr := &http.Transport{MaxIdleConnsPerHost: *trainers, DisableKeepAlives: *transport == "close"}
	if *transport == "h2c" {
		p := new(http.Protocols)
		p.SetUnencryptedHTTP2(true)
		tr.Protocols = p
		srv.Config.Protocols = p
	}
	srv.Config.ReadHeaderTimeout = 5 * time.Second
	srv.Config.ReadTimeout = 10 * time.Second
	srv.Config.WriteTimeout = 35 * time.Second
	srv.Config.IdleTimeout = time.Minute
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: time.Hour}, srv.URL + "/v1/"
}

func roundTrip(ctx context.Context, c *http.Client, method, url string, body io.Reader, n int64) error {
	r, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", auth)
	if method == http.MethodPut {
		r.ContentLength = n
	}
	resp, err := c.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, b)
	}
	got, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		return err
	}
	if method == http.MethodGet && got != n {
		return fmt.Errorf("download: %d bytes, want %d", got, n)
	}
	return nil
}

func payload() func(int, int) string {
	values := make([]string, 300)
	for i := range values {
		values[i] = fmt.Sprintf(`"train/metric_%03d":%.8f`, i, float64(i)/301)
	}
	metrics := strings.Join(values, ",")
	field := `"metrics":{` + metrics + `}`
	switch *operation {
	case "evals":
		field = `"name":"eval/holdout","value":0.6,"n":100`
	case "artifacts":
		field = `"kind":"checkpoint","uri":"s3://objects/checkpoint.bin","bytes":200000000,"sha256":"` + strings.Repeat("a", 64) + `"`
	}
	return func(worker, index int) string {
		var b strings.Builder
		b.Grow((len(field) + 60) * *iterations)
		if *iterations > 1 {
			b.WriteByte('[')
		}
		for i := range *iterations {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"run":{"name":"trainer-%d"},"step":%d,`, worker, index**iterations+i)
			b.WriteString(field)
			b.WriteByte('}')
		}
		if *iterations > 1 {
			b.WriteByte(']')
		}
		return b.String()
	}
}

func report(op string, d []time.Duration, start time.Time, failures int64) {
	elapsed := time.Since(start).Seconds()
	slices.Sort(d)
	fmt.Printf("LOAD %s %d %d %.3f %d %d %.4f %.4f %.4f %.4f %.4f\n", op, *iterations, *trainers, *offered, len(d), failures, (float64(len(d))-float64(failures))/elapsed, percentile(d, 50), percentile(d, 90), percentile(d, 99), percentile(d, 99.9))
}

func TestLoad(t *testing.T) {
	if *trainers < 1 || *requests < *trainers || *iterations < 1 || *offered < 0 {
		t.Fatal("invalid workload")
	}
	if *operation == "filesystem" || *operation == "s3" {
		loadObjects(t)
		return
	}
	c, url := loadClient(t, nil)
	data := payload()
	send := func(worker, i int) error {
		return roundTrip(t.Context(), c, "POST", url+*operation, strings.NewReader(data(worker, i)), 0)
	}
	if err := send(0, -1); err != nil {
		t.Fatal(err)
	}
	latency := make([]time.Duration, *requests)
	var wg sync.WaitGroup
	var failures atomic.Int64
	start := time.Now()
	for w := range *trainers {
		wg.Go(func() {
			for i := w; i < *requests; i += *trainers {
				due := time.Now()
				// Each trainer has a deterministic queue. If it falls behind, the next
				// request still pays all time since its original scheduled arrival.
				if *offered > 0 {
					due = arrival(start, i, *offered)
					time.Sleep(time.Until(due))
				}
				err := send(w, i)
				latency[i] = time.Since(due)
				if err != nil && failures.Add(1) == 1 {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	report(*operation, latency, start, failures.Load())
}
