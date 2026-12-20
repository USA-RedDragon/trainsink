// Package config holds the service configuration.
package config

import (
	"errors"
	"strings"
)

//go:generate go tool configulator -type Config

// Config is loaded from YAML, environment variables and flags.
type Config struct {
	LogLevel    string      `name:"log-level" default:"info" description:"Logging level: debug, info, warn or error"`
	HTTP        HTTP        `name:"http"`
	Persistence Persistence `name:"persistence"`
	Tokens      []string    `name:"tokens" required:"true" secret:"true" description:"Accepted bearer tokens (comma-separated in the environment)"`
}

// HTTP sets the listener address.
type HTTP struct {
	Bind string `name:"bind" default:"::" description:"Listen address without brackets"`
	Port uint16 `name:"port" short:"p" default:"8080" description:"Listen port"`
}

// Persistence selects the storage providers.
type Persistence struct {
	Database Database `name:"database"`
}

// DatabaseDriver names a supported database backend.
type DatabaseDriver string

// DatabaseDriverPostgres writes to PostgreSQL.
const DatabaseDriverPostgres DatabaseDriver = "postgres"

// Database selects a driver and its options.
type Database struct {
	Driver          DatabaseDriver  `name:"driver" default:"postgres" description:"Database driver (postgres)"`
	PostgresOptions PostgresOptions `name:"postgres"`
}

// PostgresOptions configures PostgreSQL access.
type PostgresOptions struct {
	DSN        string `name:"dsn" required:"true" secret:"true" description:"PostgreSQL connection string"`
	RequireTLS bool   `name:"require-tls" default:"true" description:"Reject plaintext connections, including fallback hosts"`
}

// Validate checks the effective settings.
func (c Config) Validate() error {
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("invalid log level")
	}
	if c.Persistence.Database.Driver != DatabaseDriverPostgres {
		return errors.New("unknown database driver")
	}
	if strings.TrimSpace(c.Persistence.Database.PostgresOptions.DSN) == "" {
		return errors.New("empty database DSN")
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
