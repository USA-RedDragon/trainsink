package web_test

import (
	"context"
	"testing"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/store"
)

func testPointReplay(t *testing.T, db *testDB, st store.Store, sample store.Iteration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(194723,1)"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{1, 0} {
		n, err := st.Write(ctx, []store.Iteration{sample, sample})
		if err != nil || n != want {
			t.Fatalf("replay changed %d points, want %d: %v", n, want, err)
		}
	}
	check(t, db, "SELECT count(*) FROM points WHERE value=1.25 AND step=9007199254740993", 1)
}
