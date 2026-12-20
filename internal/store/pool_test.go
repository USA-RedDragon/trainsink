package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"gorm.io/driver/mysql"
)

func TestTLS(t *testing.T) {
	t.Parallel()
	for _, tlsPolicy := range []string{"disable", "prefer", "allow", "require", "verify-full", "invalid"} {
		var cfg config.Config
		cfg.Persistence.Database.Driver = config.DatabaseDriverPostgres
		cfg.Persistence.Database.PostgresOptions = config.PostgresOptions{DSN: "postgres://example.com/db?sslmode=" + tlsPolicy, RequireTLS: true}
		db, err := store.New(&cfg)
		if err == nil {
			db.Close()
		}
		if (err == nil) != (tlsPolicy == "require" || tlsPolicy == "verify-full") {
			t.Errorf("unexpected TLS policy for %s", tlsPolicy)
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

func TestMySQLTLS(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		params      string
		require, ok bool
	}{
		{"", true, false}, {"tls=false", true, false}, {"tls=preferred", true, false}, {"tls=true&allowFallbackToPlaintext=true", true, false}, {"tls=true", true, true}, {"tls=false", false, true}, {"tls=invalid", false, false},
	} {
		var cfg config.Config
		cfg.Persistence.Database.Driver = config.DatabaseDriverMySQL
		cfg.Persistence.Database.MySQLOptions = config.MySQLOptions{DSN: "user:secret@tcp(example.com:3306)/db?" + tc.params, RequireTLS: tc.require}
		db, err := store.New(&cfg)
		if err == nil {
			db.Close()
		}
		if (err == nil) != tc.ok {
			t.Errorf("unexpected MySQL TLS policy for %q, require=%t: %v", tc.params, tc.require, err)
		}
		if err != nil && (strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "example.com")) {
			t.Error("DSN leaked")
		}
	}
}

func TestSQLite(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "metrics?#%.db")
	db, err := store.OpenDatabase(config.Database{Driver: config.DatabaseDriverSQLite, SQLiteOptions: config.SQLiteOptions{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	for stmt, want := range map[string]string{"PRAGMA foreign_keys": "1", "PRAGMA journal_mode": "wal", "PRAGMA busy_timeout": "5000", "SELECT count(*) FROM sqlite_master": "0"} {
		var got string
		if err := pool.QueryRowContext(t.Context(), stmt).Scan(&got); err != nil || got != want {
			t.Errorf("%s: got %q, want %q: %v", stmt, got, want, err)
		}
	}
	other, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.ExecContext(t.Context(), "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := other.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") {
		t.Errorf("expected immediate write lock, got %v", err)
	}
}

func TestMySQLTimeAndRowCount(t *testing.T) {
	t.Parallel()
	dialect, err := store.MySQLDialect(config.MySQLOptions{DSN: "user@tcp(example.com)/db?parseTime=false&loc=Local&clientFoundRows=true&time_zone=SYSTEM"})
	if err != nil {
		t.Fatal(err)
	}
	my, ok := dialect.(*mysql.Dialector)
	if !ok {
		t.Fatal("expected MySQL dialect")
	}
	cfg := my.DSNConfig
	if !cfg.ParseTime || cfg.Loc != time.UTC || cfg.Params["time_zone"] != "'+00:00'" || cfg.ClientFoundRows {
		t.Error("expected UTC timestamps and affected row counts")
	}
}
