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
	db.migrate(t, "005.sql")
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
	*metrics["metric999"] = 42
	write(1)
	check(t, db, `SELECT count(*) FROM points JOIN metrics ON metric_id=metrics.id WHERE metrics.name='metric999' AND value=42`, 1)
}

func testPermanentMetrics(t *testing.T, db *testDB) {
	t.Helper()
	db.exec(t, `INSERT INTO metrics (id,name) VALUES (-42,'permanent')`)
	statements := []string{
		`UPDATE metrics SET name='renamed' WHERE id=-42`,
		`UPDATE metrics SET id=-43 WHERE id=-42`,
		`DELETE FROM metrics WHERE id=-42`,
	}
	if !db.postgres() {
		statements = append(statements, `REPLACE INTO metrics (id,name) VALUES (-42,'renamed')`)
	}
	for _, stmt := range statements {
		if _, err := db.ExecContext(t.Context(), stmt); err == nil {
			t.Errorf("allowed catalog mutation: %s", stmt)
		}
	}
	check(t, db, `SELECT count(*) FROM metrics WHERE id=-42 AND name='permanent'`, 1)
}
