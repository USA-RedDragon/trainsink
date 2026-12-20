package store_test

import (
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store"
)

func TestTLS(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"disable", "prefer", "allow", "require", "verify-full", "invalid"} {
		db, err := store.Open(t.Context(), config.DB{DSN: "postgres://example.com/db?sslmode=" + mode, RequireTLS: true})
		if db != nil {
			db.Close()
		}
		if (err == nil) != (mode == "require" || mode == "verify-full") {
			t.Errorf("unexpected TLS policy for %s", mode)
		}
		if err != nil && strings.Contains(err.Error(), "example.com") {
			t.Error("DSN leaked")
		}
	}
}
