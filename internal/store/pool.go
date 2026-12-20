package store

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/glebarez/sqlite"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openDatabase(c config.Database) (*gorm.DB, error) {
	var dialect gorm.Dialector
	var err error
	switch c.Driver {
	case config.DatabaseDriverPostgres:
		dialect, err = postgresDialect(c.PostgresOptions)
	case config.DatabaseDriverMySQL:
		dialect, err = mysqlDialect(c.MySQLOptions)
	case config.DatabaseDriverSQLite:
		path, err := filepath.Abs(c.SQLiteOptions.Path)
		if err != nil {
			return nil, err
		}
		file := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
		dialect = sqlite.Open(file.String() + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	default:
		return nil, fmt.Errorf("unknown database driver: %s", c.Driver)
	}
	if err != nil {
		return nil, err
	}
	return gorm.Open(dialect, &gorm.Config{Logger: logger.Discard, DisableAutomaticPing: true})
}

func postgresDialect(c config.PostgresOptions) (gorm.Dialector, error) {
	cfg, err := pgxpool.ParseConfig(c.DSN)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL configuration")
	}
	if c.RequireTLS {
		if cfg.ConnConfig.TLSConfig == nil {
			return nil, errors.New("database requires TLS: set sslmode=require or verify-full")
		}
		for _, fallback := range cfg.ConnConfig.Fallbacks {
			if fallback.TLSConfig == nil {
				return nil, errors.New("database requires TLS: plaintext fallback not allowed")
			}
		}
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "public"
	pool := stdlib.OpenDB(*cfg.ConnConfig)
	pool.SetMaxOpenConns(int(cfg.MaxConns))
	pool.SetConnMaxIdleTime(cfg.MaxConnIdleTime)
	pool.SetConnMaxLifetime(cfg.MaxConnLifetime)
	return postgres.New(postgres.Config{Conn: pool}), nil
}

func mysqlDialect(c config.MySQLOptions) (gorm.Dialector, error) {
	cfg, err := mysqlDriver.ParseDSN(c.DSN)
	if err != nil {
		return nil, errors.New("invalid MySQL configuration")
	}
	if c.RequireTLS && (cfg.TLS == nil || cfg.AllowFallbackToPlaintext) {
		return nil, errors.New("database requires TLS: set tls=true and disable plaintext fallback")
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.ClientFoundRows = false
	if cfg.Params == nil {
		cfg.Params = make(map[string]string)
	}
	cfg.Params["time_zone"] = "'+00:00'"
	return mysql.New(mysql.Config{DSNConfig: cfg, SkipInitializeWithVersion: true}), nil
}
