// Package web serves the batch API and operational endpoints.
package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const validation = "validation"

// Store checks readiness and commits each batch as a unit.
type Store interface {
	Ready(context.Context) error
	Write(context.Context, []store.Iteration) (int64, error)
}

type server struct {
	db       Store
	tokens   [][sha256.Size]byte
	points   prometheus.Counter
	requests *prometheus.CounterVec
	latency  prometheus.Histogram
}

// New returns a handler with its own token set and Prometheus registry.
func New(db Store, tokens []string) http.Handler {
	s := &server{db: db,
		points:   prometheus.NewCounter(prometheus.CounterOpts{Name: "trainsink_points_total", Help: "New or changed points committed."}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "trainsink_requests_total", Help: "Ingestion requests by endpoint and outcome."}, []string{"endpoint", "code", "reason"}),
		latency:  prometheus.NewHistogram(prometheus.HistogramOpts{Name: "trainsink_request_duration_seconds", Help: "Ingestion request latency including commit."}),
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(s.points, s.requests, s.latency)
	for _, token := range tokens {
		s.tokens = append(s.tokens, sha256.Sum256([]byte(token)))
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /readyz", s.ready)
	for _, endpoint := range []string{"batch", "evals", "artifacts"} {
		mux.HandleFunc("POST /v1/"+endpoint, func(w http.ResponseWriter, r *http.Request) {
			timer := prometheus.NewTimer(s.latency)
			defer timer.ObserveDuration()
			code, reason, message := s.ingest(w, r)
			s.requests.WithLabelValues(endpoint, strconv.Itoa(code), reason).Inc()
			if message != "" {
				http.Error(w, message, code)
				return
			}
			w.WriteHeader(code)
		})
	}
	return mux
}

func (s *server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.Ready(ctx); err != nil {
		if errors.Is(err, store.ErrSchema) {
			http.Error(w, store.ErrSchema.Error(), http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
	}
}

func (s *server) authorized(header string) bool {
	scheme, token, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return false
	}
	digest := sha256.Sum256([]byte(token))
	match := 0
	for _, want := range s.tokens {
		match |= subtle.ConstantTimeCompare(digest[:], want[:])
	}
	return match == 1
}

func (s *server) ingest(w http.ResponseWriter, r *http.Request) (int, string, string) {
	if !s.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		return http.StatusUnauthorized, "auth", "bearer token required"
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return http.StatusRequestEntityTooLarge, "too_large", "body exceeds 8 MiB"
	}
	items, decodeErr := decode(r.URL.Path, data)
	if err != nil || decodeErr != nil || len(items) == 0 {
		return http.StatusBadRequest, "bad_json", "expected a JSON object or nonempty array with known fields and finite numbers"
	}
	if message := validateBatch(items); message != "" {
		return http.StatusBadRequest, validation, message
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	count, err := s.db.Write(ctx, items)
	if errors.Is(err, store.ErrCatalogFull) {
		return http.StatusConflict, validation, "not enough metric IDs remaining"
	}
	if errors.Is(err, store.ErrAmbiguousRun) {
		return http.StatusConflict, validation, "ambiguous run name"
	}
	if errors.Is(err, store.ErrInvalidValue) {
		return http.StatusBadRequest, validation, "value cannot be represented in storage"
	}
	if err != nil {
		return http.StatusServiceUnavailable, "database", "database write failed"
	}
	s.points.Add(float64(count))
	return http.StatusOK, "ok", ""
}
