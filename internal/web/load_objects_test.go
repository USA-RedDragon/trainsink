//go:build loadtest

package web_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
)

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// The unit-test bucket retains every part. For multi-GB tests use the same
// multipart protocol with a byte counter and regenerate the zero stream.
func loadBucket(t *testing.T) string {
	t.Helper()
	var received atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET":
			_, _ = io.CopyN(w, zeros{}, received.Load())
		case r.URL.Query().Has("uploads"):
			received.Store(0)
			fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == "PUT":
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				t.Error(err)
			}
			received.Add(n)
			w.Header().Set("ETag", `"part"`)
		case r.Method == "POST":
			_, _ = io.Copy(io.Discard, r.Body)
			if received.Load() != *size {
				t.Errorf("got %d uploaded bytes", received.Load())
			}
			fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"object"</ETag></CompleteMultipartUploadResult>`)
		default:
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func loadObjects(t *testing.T) {
	t.Helper()
	if *trainers != 1 || *size < 1 {
		t.Fatal("use one trainer and a positive byte count")
	}
	dir := t.TempDir()
	cfg := config.Uploads{Driver: config.UploadsDriver(*operation), MaxBytes: 10 << 30, FilesystemOptions: config.FilesystemOptions{Directory: dir}}
	if *operation == "s3" {
		cfg.S3Options = config.S3Options{Endpoint: loadBucket(t), PathStyle: true, Bucket: "objects", Region: "us-east-1", AccessKey: "test", SecretKey: "example", PartSize: *part, Concurrency: *inFlight}
	}
	objects, err := storage.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, url := loadClient(t, objects)
	for i := range *requests {
		key := fmt.Sprintf("trainer/checkpoint/%d/test.bin", i)
		for _, method := range []string{"PUT", "GET"} {
			var body io.Reader
			if method == "PUT" {
				body = io.LimitReader(zeros{}, *size)
			}
			start := time.Now()
			if err := roundTrip(t.Context(), c, method, url+"artifacts/"+key, body, *size); err != nil {
				t.Fatal(err)
			}
			elapsed := time.Since(start)
			fmt.Printf("STREAM %s %s %d %d %.4f %.4f\n", *operation, method, *size, *part, float64(elapsed)/1e6, float64(*size)/1e6/elapsed.Seconds())
		}
		if *operation == "filesystem" {
			if err := os.Remove(filepath.Join(dir, key)); err != nil {
				t.Fatal(err)
			}
		}
	}
}
