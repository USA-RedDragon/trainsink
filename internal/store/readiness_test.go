package store_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store"
)

func TestEmptySchema(t *testing.T) {
	t.Parallel()
	var c config.Config
	c.Persistence.Database.Driver = config.DatabaseDriverSQLite
	c.Persistence.Database.SQLiteOptions.Path = filepath.Join(t.TempDir(), "empty.db")
	db, err := store.New(&c)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := store.MaxConnections(db); got != 1 {
		t.Fatalf("SQLite writer connection limit = %d, want 1", got)
	}
	if err = db.Ready(t.Context()); !errors.Is(err, store.ErrSchema) {
		t.Fatalf("empty schema: %v", err)
	}
}
