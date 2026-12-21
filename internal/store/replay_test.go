package store_test

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store"
)

func TestReplayChanges(t *testing.T) {
	t.Parallel()
	var c config.Config
	c.Persistence.Database.Driver = config.DatabaseDriverSQLite
	c.Persistence.Database.SQLiteOptions.Path = filepath.Join(t.TempDir(), "replay.db")
	s, err := store.New(&c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pool := store.PoolForTest(s)
	pool.SetMaxOpenConns(1)
	files, err := filepath.Glob("../../migrations/sqlite/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(t.Context(), string(data)); err != nil {
			t.Fatal(err)
		}
	}
	step, other, score := int64(10), int64(11), 1.0
	for _, item := range []store.Iteration{
		{Run: store.Run{Name: "eval"}, Step: &step, Evals: []store.Eval{{Name: "score", Value: &score}}},
		{Run: store.Run{Name: "artifact"}, Step: &step, Artifact: &store.Artifact{Kind: "model", URI: "s3://bucket/a", SHA256: strings.Repeat("a", 64), Bytes: &step}},
	} {
		meta := make(map[string]jsontext.Value)
		if item.Artifact != nil {
			item.Artifact.Meta = meta
		} else {
			item.Evals[0].Details = meta
		}
		batch := []store.Iteration{item, item}
		batch[1].Step = &other
		// changes() counts only the last statement. Two fresh rows must use
		// one insert, and adjacent integers above 2^53 must remain distinct.
		for _, tc := range []struct {
			data string
			want int
		}{
			{`{"a":[9007199254740992],"b":1}`, 2},
			{`{"b":1e0,"a":[9007199254740992.0]}`, 0},
			{`{"a":[9007199254740993],"b":1}`, 2},
			{`{"a":[9007199254740993],"b":1}`, 0},
		} {
			meta["nested"] = jsontext.Value(tc.data)
			if _, err := s.Write(t.Context(), batch); err != nil {
				t.Fatal(err)
			}
			var got int
			if err := pool.QueryRowContext(t.Context(), `SELECT changes()`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("%s %s changes() = %d, want %d", item.Run.Name, tc.data, got, tc.want)
			}
		}
	}
}
