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
		var cfg config.Config
		cfg.Persistence.Database.Driver = config.DatabaseDriverPostgres
		cfg.Persistence.Database.PostgresOptions = config.PostgresOptions{DSN: "postgres://example.com/db?sslmode=" + mode, RequireTLS: true}
		db, err := store.New(&cfg)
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
func TestUnknownDriver(t *testing.T) {
	t.Parallel()
	var cfg config.Config
	cfg.Persistence.Database.Driver = "unknown"
	if db, err := store.New(&cfg); db != nil || err == nil || !strings.Contains(err.Error(), "unknown database driver") {
		t.Fatalf("unknown driver: %v", err)
	}
}
