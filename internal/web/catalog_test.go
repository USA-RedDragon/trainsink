package web_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store"
)

func TestCatalogAcrossBatches(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "catalog.db")
	db := &testDB{DB: openSQL(t, "sqlite", path)}
	db.migrations = db.DB
	db.cfg.Persistence.Database.Driver = config.DatabaseDriverSQLite
	db.cfg.Persistence.Database.SQLiteOptions.Path = path
	db.migrate(t, "001.sql")
	db.migrate(t, "004.sql")
	st := db.openStore(t)
	step := int64(7)
	metrics := make(map[string]*float64)
	for i := range 1001 {
		value := float64(i)
		metrics[fmt.Sprintf("metric%d", i)] = &value
	}
	write := func(want int64) {
		t.Helper()
		n, err := st.Write(t.Context(), []store.Iteration{{Run: store.Run{Name: "catalog"}, Step: &step, Metrics: metrics}})
		if err != nil || n != want {
			t.Fatalf("changed %d points, want %d: %v", n, want, err)
		}
	}
	write(1001)
	write(0)
	// A catalog edit between transactions must not redirect the next write.
	db.exec(t, `UPDATE metrics SET name='renamed' WHERE name='metric999'`)
	write(1)
	check(t, db, `SELECT count(*) FROM points JOIN metrics ON metric_id=metrics.id WHERE metrics.name='metric999' AND value=999`, 1)
	check(t, db, `SELECT count(*) FROM points JOIN metrics ON metric_id=metrics.id WHERE metrics.name='renamed' AND value=999`, 1)
}
