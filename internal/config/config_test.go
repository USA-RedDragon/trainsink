package config_test

import (
	"strings"
	"testing"

	"github.com/USA-RedDragon/configulator/v2"
	"github.com/USA-RedDragon/trainsink/internal/config"
)

func TestConfig(t *testing.T) {
	t.Parallel()
	env := map[string]string{"TRAINSINK_TOKENS": "first,second", "TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN": "postgres://example.com/db?sslmode=require"}
	loader := configulator.New(config.ConfigSchema()).WithEnvironmentVariables(&configulator.EnvironmentVariableOptions{Prefix: "TRAINSINK_", Separator: "_"}).WithEnviron(func(key string) (string, bool) { val, ok := env[key]; return val, ok })
	cfg, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Persistence.Database.Driver != config.DatabaseDriverPostgres || !cfg.Persistence.Database.PostgresOptions.RequireTLS || len(cfg.Tokens) != 2 || cfg.HTTP.Port != 8080 {
		t.Fatal("unexpected defaults or environment")
	}
	if strings.Contains(cfg.PrintConfig(), "first") || strings.Contains(cfg.PrintConfig(), "example.com") {
		t.Error("secrets visible")
	}
	cfg.Persistence.Database.Driver = "unknown"
	if cfg.Validate() == nil {
		t.Error("accepted invalid database driver")
	}
	cfg.Persistence.Database.Driver = config.DatabaseDriverPostgres
	for _, tokens := range [][]string{nil, {""}, {"valid", " "}} {
		cfg.Tokens = tokens
		if cfg.Validate() == nil {
			t.Error("accepted blank token")
		}
	}
	cfg.Tokens = []string{"valid"}
	cfg.LogLevel = "other"
	if cfg.Validate() == nil {
		t.Error("accepted bad log level")
	}
	cfg.LogLevel = "info"
	cfg.Persistence.Database.PostgresOptions.DSN = " "
	if cfg.Validate() == nil {
		t.Error("accepted blank DSN")
	}
}
