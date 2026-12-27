package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
)

var segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,254}$`)

func ValidSegment(value string) bool { return segmentPattern.MatchString(value) }

func expectedDigest(h http.Header) (string, error) {
	expected := ""
	for _, value := range h.Values("X-Content-SHA256") {
		value = strings.ToLower(value)
		if !shaPattern.MatchString(value) || (expected != "" && value != expected) {
			return "", storage.ErrChecksum
		}
		expected = value
	}
	for _, value := range h.Values("Digest") {
		alg, encoded, ok := strings.Cut(value, "=")
		digest, err := base64.StdEncoding.DecodeString(encoded)
		if !ok || !strings.EqualFold(alg, "sha-256") || err != nil || len(digest) != sha256.Size {
			return "", storage.ErrChecksum
		}
		value = hex.EncodeToString(digest)
		if expected != "" && expected != value {
			return "", storage.ErrChecksum
		}
		expected = value
	}
	return expected, nil
}

func (s *server) transfer(w http.ResponseWriter, r *http.Request, objects storage.Storage) {
	if !s.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "bearer token required", http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), artifactsPath+"/"), "/")
	if len(parts) != 4 || !segmentPattern.MatchString(parts[0]) || !segmentPattern.MatchString(parts[1]) || !segmentPattern.MatchString(parts[3]) {
		http.Error(w, "invalid artifact key", http.StatusBadRequest)
		return
	}
	step, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || strconv.FormatInt(step, 10) != parts[2] {
		http.Error(w, "invalid step", http.StatusBadRequest)
		return
	}
	key := strings.Join(parts, "/")
	// Large objects outlive the JSON request deadlines.
	control := http.NewResponseController(w)
	deadline := time.Now().Add(time.Hour)
	_ = control.SetReadDeadline(deadline)
	_ = control.SetWriteDeadline(deadline)
	if r.Method == http.MethodGet {
		download(w, r, objects, key)
		return
	}
	expected, err := expectedDigest(r.Header)
	if err != nil {
		http.Error(w, "invalid SHA-256 header", http.StatusBadRequest)
		return
	}
	obj, err := objects.Put(r.Context(), key, r.Body, expected)
	if err != nil {
		uploadError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), writeTimeout)
	defer cancel()
	_, err = s.db.Write(ctx, []store.Iteration{{Run: store.Run{Name: parts[0]}, Step: &step, Artifact: &store.Artifact{Kind: parts[1], URI: obj.URI, SHA256: obj.SHA256, Bytes: &obj.Bytes}}})
	if err != nil {
		uploadError(w, err)
		return
	}
	w.Header().Set("X-Content-SHA256", obj.SHA256)
	w.WriteHeader(http.StatusOK)
}

func uploadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrConflict), errors.Is(err, store.ErrAmbiguousRun):
		http.Error(w, "artifact conflict", http.StatusConflict)
	case errors.Is(err, storage.ErrChecksum):
		http.Error(w, "SHA-256 mismatch", http.StatusBadRequest)
	case errors.Is(err, storage.ErrTooLarge):
		http.Error(w, "object too large", http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "artifact unavailable", http.StatusServiceUnavailable)
	}
}

func download(w http.ResponseWriter, r *http.Request, objects storage.Storage, key string) {
	body, err := objects.Get(r.Context(), key)
	if errors.Is(err, storage.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "artifact unavailable", http.StatusServiceUnavailable)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-store")
	if _, err = io.Copy(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}
