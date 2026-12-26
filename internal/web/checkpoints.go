package web

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
)

const checkpointsPath = "/v1/checkpoints/{run}"

func (s *server) checkpoints(w http.ResponseWriter, r *http.Request, objects storage.Storage) {
	if !s.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "bearer token required", http.StatusUnauthorized)
		return
	}
	name := r.PathValue("run")
	if !segmentPattern.MatchString(name) {
		http.Error(w, "invalid run", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), writeTimeout)
	defer cancel()
	prefix := objects.URI(name+"/checkpoint") + "/"
	result, err := s.db.Checkpoints(ctx, name, func(step int64, uri string) (string, bool) {
		file, ok := strings.CutPrefix(uri, prefix+strconv.FormatInt(step, 10)+"/")
		return file, ok && segmentPattern.MatchString(file)
	})
	switch {
	case errors.Is(err, store.ErrAmbiguousRun):
		http.Error(w, "ambiguous run name", http.StatusConflict)
	case err != nil:
		http.Error(w, "database read failed", http.StatusServiceUnavailable)
	case result == nil:
		http.NotFound(w, r)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		if err = json.MarshalWrite(w, result); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}
