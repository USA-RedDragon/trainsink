package web_test

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

// Use an already migrated disposable Postgres database, or a private SQLite file.
func memoryStore(b *testing.B) store.Store {
	b.Helper()
	var cfg config.Config
	db := &cfg.Persistence.Database
	if socket := os.Getenv("TRAINSINK_BENCH_SOCKET"); socket != "" {
		db.Driver = config.DatabaseDriverPostgres
		db.PostgresOptions.DSN = "user=writer dbname=experiments sslmode=disable host='" + socket + "'"
	} else {
		db.Driver = config.DatabaseDriverSQLite
		path := filepath.Join(b.TempDir(), "metrics.db")
		db.SQLiteOptions.Path = path
		conn, err := sql.Open("sqlite", path)
		if err != nil {
			b.Fatal(err)
		}
		defer conn.Close()
		for _, name := range sqliteMigrations(b) {
			data, err := os.ReadFile(name)
			if err != nil {
				b.Fatal(err)
			}
			if _, err = conn.ExecContext(b.Context(), string(data)); err != nil {
				b.Fatal(err)
			}
		}
	}
	st, err := store.New(&cfg)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(st.Close)
	return st
}

func memoryBody(path string, width, rows int) string {
	var metrics strings.Builder
	for j := range width {
		if j > 0 {
			metrics.WriteByte(',')
		}
		fmt.Fprintf(&metrics, `"train/layer/%04d":%d.125`, j, j)
	}
	var body strings.Builder
	body.WriteByte('[')
	for j := range rows {
		if j > 0 {
			body.WriteByte(',')
		}
		fmt.Fprintf(&body, `{"run":{"name":"train"},"step":%010d,`, 1000000000+j)
		switch path {
		case batchEndpoint:
			fmt.Fprintf(&body, `"metrics":{%s}}`, metrics.String())
		case evalsEndpoint:
			body.WriteString(`"name":"val/loss","n":256,"value":0.45,"details":{"seed":124}}`)
		default:
			fmt.Fprintf(&body, `"kind":"checkpoint","bytes":200000000,"uri":"s3://weights/train/%d.bin","sha256":"%s","meta":{"format":"torch"}}`, j, strings.Repeat("a", 64))
		}
	}
	body.WriteByte(']')
	return body.String()
}

func BenchmarkMemory(b *testing.B) {
	const registration = "/v1/artifacts"
	for _, tc := range []struct {
		name, path  string
		width, rows int
	}{
		{"Single", batchEndpoint, 100, 1}, {"Batch", batchEndpoint, 1000, 4}, {"Eval", evalsEndpoint, 0, 16}, {"Artifact", registration, 0, 16},
	} {
		b.Run(tc.name, func(b *testing.B) {
			h := web.New(memoryStore(b), []string{token})
			template := memoryBody(tc.path, tc.width, tc.rows)
			next := time.Now().UnixNano()
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				body := strings.ReplaceAll(template, `"name":"train"`, `"name":"train-`+strconv.Itoa(os.Getpid())+`"`)
				for i := range tc.rows {
					body = strings.Replace(body, `"step":`+strconv.Itoa(1000000000+i)+`,`, `"step":`+strconv.FormatInt(next, 10)+`,`, 1)
					next++
				}
				b.StartTimer()
				if w := request(h, tc.path, auth, body); w.Code != http.StatusOK {
					b.Fatal(w.Code, w.Body)
				}
			}
		})
	}
}

type memoryZeros struct{}

func (memoryZeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// Stream zeros instead of retaining a second object-sized copy in the fake.
func memoryBucket(b *testing.B) config.Uploads {
	var size atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			w.Header().Set("Content-Length", strconv.FormatInt(size.Load(), 10))
			if _, err := io.CopyN(w, memoryZeros{}, size.Load()); err != nil {
				b.Error(err)
			}
		case r.URL.Query().Has("uploads"):
			size.Store(0)
			fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut:
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				b.Error(err)
			}
			size.Add(n)
			w.Header().Set("ETag", `"part"`)
		default:
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				b.Error(err)
			}
			fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"done"</ETag></CompleteMultipartUploadResult>`)
		}
	}))
	b.Cleanup(server.Close)
	return config.Uploads{Driver: config.UploadsDriverS3, S3Options: config.S3Options{Endpoint: server.URL, Bucket: "objects", Region: "us-east-1", PathStyle: true, AccessKey: "test", SecretKey: "example"}}
}

func memoryRoundTrip(b *testing.B, server *httptest.Server, size int64) {
	b.Helper()
	for _, method := range []string{http.MethodPut, http.MethodGet} {
		var body io.Reader
		if method == http.MethodPut {
			body = io.LimitReader(memoryZeros{}, size)
		}
		req, err := http.NewRequestWithContext(b.Context(), method, server.URL+objectPath, body)
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Authorization", auth)
		res, err := server.Client().Do(req)
		if err != nil {
			b.Fatal(err)
		}
		n, err := io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || (method == http.MethodGet && n != size) {
			b.Fatal(err, res.StatusCode, n, size)
		}
	}
}

func BenchmarkMemoryObject(b *testing.B) {
	if os.Getenv("TRAINSINK_BENCH_LARGE") == "" {
		b.Skip("set TRAINSINK_BENCH_LARGE for disk and loopback benchmarks")
	}
	for _, driver := range []string{"FS", "S3"} {
		for _, size := range []int64{200000000, 5000000000} {
			b.Run(driver+strconv.FormatInt(size/1000000, 10), func(b *testing.B) {
				dir := b.TempDir()
				cfg := config.Uploads{Driver: config.UploadsDriverFilesystem, FilesystemOptions: config.FilesystemOptions{Directory: dir}}
				if driver == "S3" {
					cfg = memoryBucket(b)
				}
				objects, err := storage.New(b.Context(), cfg)
				if err != nil {
					b.Fatal(err)
				}
				server := httptest.NewServer(web.NewWithStorage(memoryStore(b), []string{token}, objects))
				b.Cleanup(server.Close)
				memoryRoundTrip(b, server, 4096)
				if driver == "FS" {
					if err = os.Remove(filepath.Join(dir, "trial/checkpoint/123/example.bin")); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportAllocs()
				b.SetBytes(2 * size)
				for b.Loop() {
					memoryRoundTrip(b, server, size)
					if driver == "FS" {
						if err = os.Remove(filepath.Join(dir, "trial/checkpoint/123/example.bin")); err != nil {
							b.Fatal(err)
						}
					}
				}
			})
		}
	}
}
