// Package config holds the service configuration.
package config

import (
	"errors"
	"strings"
	"time"
)

//go:generate go tool configulator -type Config

// Config is loaded from YAML, environment variables and flags.
type Config struct {
	LogLevel    string      `name:"log-level" default:"info" description:"Logging level: debug, info, warn or error"`
	HTTP        HTTP        `name:"http"`
	Metrics     Metrics     `name:"metrics"`
	PProf       PProf       `name:"pprof"`
	Persistence Persistence `name:"persistence"`
	Tokens      []string    `name:"tokens" required:"true" secret:"true" description:"Accepted bearer tokens (comma-separated in the environment)"`
}

// HTTP sets the listener address.
type HTTP struct {
	DrainDelay      time.Duration `name:"drain-delay" default:"5s" description:"Keep serving after readiness fails during shutdown"`
	ShutdownTimeout time.Duration `name:"shutdown-timeout" default:"2m" description:"Time allowed for in-flight requests after draining"`
	Bind            string        `name:"bind" default:"[::]" description:"API listen address (IPv4 or IPv6)"`
	Port            uint16        `name:"port" short:"p" default:"8080" description:"Listen port"`
}

// Persistence selects the storage providers.
type Persistence struct {
	Database Database `name:"database"`
	Uploads  Uploads  `name:"uploads"`
}

// DatabaseDriver names a supported database backend.
type DatabaseDriver string

const (
	DatabaseDriverPostgres DatabaseDriver = "postgres"
	DatabaseDriverMySQL    DatabaseDriver = "mysql"
	DatabaseDriverSQLite   DatabaseDriver = "sqlite"
)

// Database selects a driver and its options.
type Database struct {
	Driver          DatabaseDriver  `name:"driver" default:"postgres" description:"Database driver (postgres, mysql or sqlite)"`
	PostgresOptions PostgresOptions `name:"postgres"`
	MySQLOptions    MySQLOptions    `name:"mysql"`
	SQLiteOptions   SQLiteOptions   `name:"sqlite"`
}

// PostgresOptions configures PostgreSQL access.
type PostgresOptions struct {
	DSN        string `name:"dsn" secret:"true" description:"PostgreSQL connection string"`
	RequireTLS bool   `name:"require-tls" default:"true" description:"Reject plaintext connections, including fallback hosts"`
}

// MySQLOptions configures MySQL access.
type MySQLOptions struct {
	DSN        string `name:"dsn" secret:"true" description:"MySQL connection string"`
	RequireTLS bool   `name:"require-tls" default:"true" description:"Reject plaintext connections and fallback to plaintext"`
}

// SQLiteOptions selects a local SQLite database file.
type SQLiteOptions struct {
	Path string `name:"path" description:"SQLite database file path"`
}

// Validate checks the effective settings.
func (c Config) Validate() error {
	if c.HTTP.DrainDelay < 0 || c.HTTP.ShutdownTimeout <= 0 {
		return errors.New("drain delay must be nonnegative and shutdown timeout positive")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("invalid log level")
	}
	if err := validateListener("metrics", c.Metrics.Bind, c.Metrics.Port, c.Metrics.TrustedProxies); err != nil {
		return err
	}
	if err := validateListener("pprof", c.PProf.Bind, c.PProf.Port, c.PProf.TrustedProxies); err != nil {
		return err
	}
	db := c.Persistence.Database
	switch db.Driver {
	case DatabaseDriverPostgres:
		if strings.TrimSpace(db.PostgresOptions.DSN) == "" {
			return errors.New("empty PostgreSQL DSN")
		}
	case DatabaseDriverMySQL:
		if strings.TrimSpace(db.MySQLOptions.DSN) == "" {
			return errors.New("empty MySQL DSN")
		}
	case DatabaseDriverSQLite:
		if strings.TrimSpace(db.SQLiteOptions.Path) == "" {
			return errors.New("empty SQLite path")
		}
	default:
		return errors.New("unknown database driver")
	}
	if err := c.Persistence.Uploads.validate(); err != nil {
		return err
	}
	if len(c.Tokens) == 0 {
		return errors.New("at least one bearer token required")
	}
	for _, token := range c.Tokens {
		if token == "" || strings.ContainsAny(token, " \t\r\n") {
			return errors.New("empty token or whitespace in token")
		}
	}
	return nil
}
