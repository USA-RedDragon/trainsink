package storage_test

import (
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
)

const (
	key      = "run/blob"
	partSize = 5 << 20
)

type bucket struct {
	mu          sync.Mutex
	t           *testing.T
	pending     map[string][]string
	next        int
	sizes       []int
	data        string
	committed   bool
	aborts      int
	race        bool
	fail        string
	autoAbort   bool
	concurrency int
	beforePart  func(string)
}

func loopback(t *testing.T, b *bucket, part, maxBytes int64) storage.Storage {
	t.Helper()
	b.t = t
	b.pending = make(map[string][]string)
	server := httptest.NewServer(b)
	t.Cleanup(server.Close)
	c := config.Uploads{Driver: config.UploadsDriverS3, MaxBytes: maxBytes, S3Options: config.S3Options{
		Endpoint: server.URL, Bucket: "objects", Region: "us-east-1", PathStyle: true, AccessKey: "test", SecretKey: "example", PartSize: part, Concurrency: b.concurrency,
	}}
	s, err := storage.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (b *bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if b.beforePart != nil && r.Method == http.MethodPut {
		b.beforePart(r.URL.Query().Get("partNumber"))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.URL.Path != "/objects/"+key || !strings.Contains(r.Header.Get("Authorization"), "Credential=test/") {
		b.t.Errorf("unexpected request: %s", r.URL)
	}
	query := r.URL.Query()
	if r.Method == http.MethodGet {
		if !b.committed {
			http.Error(w, "<Error><Code>NoSuchKey</Code></Error>", http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, b.data)
		return
	}
	if query.Has("uploads") {
		b.next++
		id := strconv.Itoa(b.next)
		b.pending[id] = nil
		fmt.Fprintf(w, "<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>", id)
		return
	}
	id := query.Get("uploadId")
	parts, ok := b.pending[id]
	if !ok && r.Method == http.MethodDelete && b.autoAbort {
		http.Error(w, "<Error><Code>NoSuchUpload</Code></Error>", http.StatusNotFound)
		return
	}
	if !ok {
		b.t.Errorf("unknown upload %q", id)
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	if b.fail == r.Method {
		http.Error(w, "<Error><Code>AccessDenied</Code></Error>", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPut:
		n := query.Get("partNumber")
		number, err := strconv.Atoi(n)
		if err != nil || number < 1 || number > 10000 {
			b.t.Errorf("unexpected part %s", n)
			return
		}
		for len(parts) < number {
			parts = append(parts, "")
			b.sizes = append(b.sizes, 0)
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			b.t.Error(err)
		}
		b.sizes[number-1] = len(data)
		parts[number-1] = string(data)
		b.pending[id] = parts
		w.Header().Set("ETag", `"tag`+n+`"`)
	case http.MethodPost:
		b.complete(w, r, id, parts)
	case http.MethodDelete:
		delete(b.pending, id)
		b.aborts++
		w.WriteHeader(http.StatusNoContent)
	default:
		b.t.Errorf("unexpected method %s", r.Method)
	}
}

func (b *bucket) complete(w http.ResponseWriter, r *http.Request, id string, parts []string) {
	if r.Header.Get("If-None-Match") != "*" {
		b.t.Error("unconditional complete")
	}
	var body struct {
		Part []struct {
			ETag       string
			PartNumber int
		}
	}
	if err := xml.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Part) != len(parts) {
		b.t.Errorf("completion: %+v, %v", body, err)
	}
	for i, p := range body.Part {
		if p.PartNumber != i+1 || p.ETag != fmt.Sprintf(`"tag%d"`, i+1) {
			b.t.Errorf("invalid completion part %+v", p)
		}
	}
	if b.committed && b.autoAbort {
		delete(b.pending, id)
	}
	if b.committed && b.race {
		http.Error(w, "<Error><Code>ConditionalRequestConflict</Code></Error>", http.StatusConflict)
		return
	}
	if b.committed {
		http.Error(w, "<Error><Code>PreconditionFailed</Code></Error>", http.StatusPreconditionFailed)
		return
	}
	b.committed = true
	b.data = strings.Join(parts, "")
	delete(b.pending, id)
	_, _ = io.WriteString(w, "<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>")
}

func TestS3Multipart(t *testing.T) {
	t.Parallel()
	b := &bucket{}
	s := loopback(t, b, partSize, partSize+3)
	data := strings.Repeat("a", partSize) + "xyz"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	got, err := s.Put(t.Context(), key, strings.NewReader(data), digest)
	want := storage.Object{URI: "s3://objects/" + key, Bytes: int64(len(data)), SHA256: digest}
	if err != nil || got != want {
		t.Fatalf("Put: %+v, %v", got, err)
	}
	r, err := s.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if err != nil || string(body) != data {
		t.Fatalf("Get: %d bytes, %v", len(body), err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sizes) != 2 || b.sizes[0] != partSize || b.sizes[1] != 3 || len(b.pending) != 0 || b.aborts != 0 {
		t.Fatalf("parts %v, pending %d, aborted %d", b.sizes, len(b.pending), b.aborts)
	}
}

type cancelReader struct{ cancel context.CancelFunc }

func (r cancelReader) Read([]byte) (int, error) { r.cancel(); return 0, context.Canceled }

func TestS3Aborts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, tc := range []struct {
		body   io.Reader
		digest string
		want   error
	}{
		{strings.NewReader(payload), strings.Repeat("f", 64), storage.ErrChecksum},
		{strings.NewReader("abcd"), "", storage.ErrTooLarge},
		{io.MultiReader(strings.NewReader(payload), iotest.ErrReader(io.ErrUnexpectedEOF)), "", io.ErrUnexpectedEOF},
		{cancelReader{cancel}, "", context.Canceled},
	} {
		b := &bucket{}
		s := loopback(t, b, partSize, 3)
		if _, err := s.Put(ctx, key, tc.body, tc.digest); !errors.Is(err, tc.want) {
			t.Errorf("got %v, want %v", err, tc.want)
		}
		b.mu.Lock()
		if b.aborts != 1 || len(b.pending) != 0 || b.committed {
			t.Errorf("%v: aborts %d, pending %d, committed %v", tc.want, b.aborts, len(b.pending), b.committed)
		}
		b.mu.Unlock()
	}
}
func TestS3Retry(t *testing.T) {
	t.Parallel()
	for _, race := range []bool{false, true} {
		b := &bucket{race: race}
		s := loopback(t, b, partSize, 100)
		if _, err := s.Get(t.Context(), key); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Get: %v", err)
		}
		first, err := s.Put(t.Context(), key, strings.NewReader(payload), "")
		if err != nil {
			t.Fatal(err)
		}
		again, err := s.Put(t.Context(), key, strings.NewReader(payload), "")
		if err != nil || first != again {
			t.Errorf("retry: %+v, %v", again, err)
		}
		if _, err = s.Put(t.Context(), key, strings.NewReader("xyz"), ""); !errors.Is(err, storage.ErrConflict) {
			t.Errorf("conflict: %v", err)
		}
		b.mu.Lock()
		if b.data != payload || len(b.pending) != 0 || b.aborts != 2 {
			t.Errorf("data %q, pending %d, aborted %d", b.data, len(b.pending), b.aborts)
		}
		b.mu.Unlock()
	}
}

type guardedReader struct {
	b    *bucket
	read int
}

func (g *guardedReader) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, io.ErrNoProgress
	}
	const size = 16 << 20
	if g.read >= size {
		g.b.mu.Lock()
		defer g.b.mu.Unlock()
		if len(g.b.sizes) != 1 || g.b.sizes[0] != size {
			return 0, errors.New("read ahead before first part was sent")
		}
		return 0, io.EOF
	}
	n := min(len(buf), size-g.read)
	g.read += n
	clear(buf[:n])
	return n, nil
}

func TestS3DefaultPartSize(t *testing.T) {
	t.Parallel()
	b := &bucket{}
	s := loopback(t, b, 0, 32<<20)
	if _, err := s.Put(t.Context(), key, &guardedReader{b: b}, ""); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sizes) != 1 {
		t.Errorf("unexpected parts %v", b.sizes)
	}
}

type trackingReader struct {
	*strings.Reader
	buffers map[*byte]bool
}

func (r *trackingReader) Read(p []byte) (int, error) {
	r.buffers[&p[:cap(p)][cap(p)-1]] = true
	return r.Reader.Read(p)
}

func TestS3Pipeline(t *testing.T) {
	t.Parallel()
	third := make(chan struct{})
	b := &bucket{concurrency: 2, beforePart: func(number string) {
		switch number {
		case "1":
			select {
			case <-third:
			case <-time.After(5 * time.Second):
				t.Error("first part blocked later uploads")
			}
		case "3":
			close(third)
		}
	}}
	data := strings.Repeat("a", partSize) + strings.Repeat("b", partSize) + "end"
	body := &trackingReader{strings.NewReader(data), make(map[*byte]bool)}
	s := loopback(t, b, partSize, int64(len(data)))
	if _, err := s.Put(t.Context(), key, body, fmt.Sprintf("%x", sha256.Sum256([]byte(data)))); err != nil {
		t.Fatal(err)
	}
	if len(body.buffers) != 2 {
		t.Errorf("used %d buffers, want 2", len(body.buffers))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.data != data {
		t.Error("out-of-order upload changed content")
	}
}

func TestS3PipelineFailure(t *testing.T) {
	t.Parallel()
	b := &bucket{concurrency: 2, fail: http.MethodPut}
	s := loopback(t, b, partSize, 3*partSize)
	body := strings.NewReader(strings.Repeat("x", 3*partSize))
	_, err := s.Put(t.Context(), key, body, "")
	type httpError interface {
		error
		HTTPStatusCode() int
	}
	if response, ok := errors.AsType[httpError](err); !ok || response.HTTPStatusCode() != http.StatusForbidden {
		t.Fatalf("lost part error: %v", err)
	}
	if body.Len() < partSize {
		t.Error("read past the two in-flight parts")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.aborts != 1 || len(b.pending) != 0 || b.committed {
		t.Errorf("aborts %d, pending %d, committed %v", b.aborts, len(b.pending), b.committed)
	}
}

func TestS3InvalidKey(t *testing.T) {
	t.Parallel()
	b := &bucket{}
	s := loopback(t, b, partSize, 100)
	if _, err := s.Put(t.Context(), "../key", strings.NewReader("x"), ""); err == nil {
		t.Error("accepted invalid upload key")
	}
	if r, err := s.Get(t.Context(), "../key"); err == nil {
		r.Close()
		t.Error("accepted invalid download key")
	}
}
func TestS3ConcurrentWriters(t *testing.T) {
	t.Parallel()
	raceWrites(t, loopback(t, &bucket{}, partSize, 100))
}

func TestS3ServiceError(t *testing.T) {
	t.Parallel()
	for _, method := range []string{http.MethodPut, http.MethodPost} {
		b := &bucket{fail: method}
		s := loopback(t, b, partSize, 100)
		if _, err := s.Put(t.Context(), key, strings.NewReader("x"), ""); err == nil {
			t.Errorf("accepted failed %s", method)
		}
		b.mu.Lock()
		if b.aborts != 1 || len(b.pending) != 0 || b.committed {
			t.Errorf("%s: aborts %d, pending %d, committed %v", method, b.aborts, len(b.pending), b.committed)
		}
		b.mu.Unlock()
	}
}

func TestS3EnvironmentCredentials(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "example")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	b := &bucket{t: t, pending: make(map[string][]string)}
	server := httptest.NewServer(b)
	t.Cleanup(server.Close)
	c := config.Uploads{Driver: config.UploadsDriverS3, MaxBytes: 100, S3Options: config.S3Options{Endpoint: server.URL, Bucket: "objects", Region: "us-east-1", PathStyle: true}}
	s, err := storage.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Put(t.Context(), key, strings.NewReader(""), "")
	if err != nil || obj.Bytes != 0 {
		t.Fatalf("empty object: %+v, %v", obj, err)
	}
	c.S3Options.SecretKey = "unpaired"
	if _, err = storage.New(t.Context(), c); err == nil {
		t.Error("incomplete credentials accepted")
	}
}

type sizedReader struct{}

func (sizedReader) Read(buf []byte) (int, error) {
	if cap(buf) > 4 {
		return 0, errors.New("allocated more than the object limit and one overflow byte")
	}
	return copy(buf, payload), io.EOF
}

func TestS3SmallLimit(t *testing.T) {
	t.Parallel()
	s := loopback(t, &bucket{}, 0, 3)
	if _, err := s.Put(t.Context(), key, sizedReader{}, ""); err != nil {
		t.Fatal(err)
	}
}
func TestS3RetryAfterServerCleanup(t *testing.T) {
	t.Parallel()
	b := &bucket{autoAbort: true, committed: true, data: payload}
	s := loopback(t, b, partSize, 100)
	if _, err := s.Put(t.Context(), key, strings.NewReader(payload), ""); err != nil {
		t.Fatal(err)
	}
}
