// Package web serves the batch API and operational endpoints.
package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	validation     = "validation"
	bodyLimitMiB   = 8
	readyTimeout   = 2 * time.Second
	writeTimeout   = 20 * time.Second
	batchPath      = "/v1/batch"
	evalsPath      = "/v1/evals"
	artifactsPath  = "/v1/artifacts"
	healthPath     = "/healthz"
	readyPath      = "/readyz"
	metricsPath    = "/metrics"
	requestsMetric = "trainsink_requests_total"
	pointsMetric   = "trainsink_points_total"
	durationMetric = "trainsink_request_duration_seconds"
)

type server struct {
	decoders sync.Pool
	db       store.Store
	tokens   [][sha256.Size]byte
	points   prometheus.Counter
	requests *prometheus.CounterVec
	latency  prometheus.Histogram
}

// Handler keeps the public API separate from its private Prometheus registry.
type Handler struct {
	http.Handler
	Metrics  http.Handler
	draining atomic.Bool
}

// Drain removes the replica from readiness without interrupting traffic.
func (h *Handler) Drain() { h.draining.Store(true) }

// New returns a handler with its own token set and Prometheus registry.
func New(db store.Store, tokens []string) *Handler {
	return NewWithStorage(db, tokens, nil)
}

// NewWithStorage enables authenticated upload and download routes.
func NewWithStorage(db store.Store, tokens []string, objects storage.Storage) *Handler {
	s := &server{db: db,
		points:   prometheus.NewCounter(prometheus.CounterOpts{Name: pointsMetric, Help: "New or changed points committed."}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: requestsMetric, Help: "Ingestion requests by endpoint and outcome."}, []string{"endpoint", "code", "reason"}),
		latency:  prometheus.NewHistogram(prometheus.HistogramOpts{Name: durationMetric, Help: "Ingestion request latency including commit."}),
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(s.points, s.requests, s.latency)
	for _, token := range tokens {
		s.tokens = append(s.tokens, sha256.Sum256([]byte(token)))
	}
	mux := http.NewServeMux()
	if objects != nil {
		mux.HandleFunc("GET "+checkpointsPath, func(w http.ResponseWriter, r *http.Request) { s.checkpoints(w, r, objects) })
	}
	metrics := http.NewServeMux()
	metrics.Handle("GET "+metricsPath, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET "+healthPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := &Handler{Metrics: metrics}
	mux.HandleFunc("GET "+readyPath, func(w http.ResponseWriter, r *http.Request) {
		if h.draining.Load() {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		s.ready(w, r)
	})
	for _, route := range []string{batchPath, evalsPath, artifactsPath} {
		endpoint := path.Base(route)
		mux.HandleFunc("POST "+route, func(w http.ResponseWriter, r *http.Request) {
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
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if objects != nil && strings.HasPrefix(r.URL.Path, artifactsPath+"/") && (r.Method == http.MethodPut || r.Method == http.MethodGet) {
			s.transfer(w, r, objects)
			return
		}
		mux.ServeHTTP(w, r)
	})
	h.Handler = api
	return h
}

func (s *server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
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
	body := http.MaxBytesReader(w, r.Body, bodyLimitMiB<<20)
	items, err := s.decode(r.URL.Path, body)
	if err != nil {
		_, readErr := io.Copy(io.Discard, body)
		if _, ok := errors.AsType[*http.MaxBytesError](readErr); ok {
			return http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("body exceeds %d MiB", bodyLimitMiB)
		}
	}
	if err != nil || len(items) == 0 {
		return http.StatusBadRequest, "bad_json", "expected a JSON object or nonempty array with known fields and finite numbers"
	}
	if message := validateBatch(items); message != "" {
		return http.StatusBadRequest, validation, message
	}
	ctx, cancel := context.WithTimeout(r.Context(), writeTimeout)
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
