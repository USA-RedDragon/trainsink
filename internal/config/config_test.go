package config_test

import (
	"strings"
	"testing"

	"github.com/USA-RedDragon/configulator/v2"
	"github.com/USA-RedDragon/trainsink/internal/config"
)

const (
	tokenEnv    = "TRAINSINK_TOKENS"
	postgresEnv = "TRAINSINK_PERSISTENCE_DATABASE_POSTGRES_DSN"
	testToken   = "test"
	testBucket  = "artifacts"
	testAccess  = "access-test"
	testSecret  = "secret-test"
)

func TestConfig(t *testing.T) {
	t.Parallel()
	env := map[string]string{tokenEnv: "first,second", postgresEnv: "postgres://example.com/db?sslmode=require"}
	cfg, err := load(env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Persistence.Database.Driver != config.DatabaseDriverPostgres || !cfg.Persistence.Database.PostgresOptions.RequireTLS || len(cfg.Tokens) != 2 || cfg.HTTP.Port != 8080 {
		t.Fatal("unexpected defaults or environment")
	}
	if strings.Contains(cfg.PrintConfig(), "first") || strings.Contains(cfg.PrintConfig(), "example.com") {
		t.Error("secrets visible")
	}
	uploads := cfg.Persistence.Uploads
	if uploads.Driver != config.UploadsDriverFilesystem || uploads.FilesystemOptions.Directory != "uploads" || uploads.MaxBytes != 10737418240 || uploads.S3Options.PartSize != 16<<20 || uploads.S3Options.Concurrency != 1 || uploads.S3Options.Region != "us-east-1" || uploads.S3Options.PathStyle {
		t.Error("unexpected upload defaults")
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

func load(env map[string]string) (*config.Config, error) {
	return configulator.New(config.ConfigSchema()).WithEnvironmentVariables(&configulator.EnvironmentVariableOptions{Prefix: "TRAINSINK_", Separator: "_"}).WithEnviron(func(key string) (string, bool) { val, ok := env[key]; return val, ok }).Load()
}

func TestDatabaseDrivers(t *testing.T) {
	t.Parallel()
	for driver, key := range map[string]string{"mysql": "MYSQL_DSN", "sqlite": "SQLITE_PATH", "postgres": "POSTGRES_DSN"} {
		env := map[string]string{tokenEnv: testToken, "TRAINSINK_PERSISTENCE_DATABASE_DRIVER": driver, "TRAINSINK_PERSISTENCE_DATABASE_" + key: " "}
		if _, err := load(env); err == nil {
			t.Errorf("accepted blank %s", key)
		}
		env["TRAINSINK_PERSISTENCE_DATABASE_"+key] = "example.com"
		cfg, err := load(env)
		if err != nil {
			t.Errorf("%s: %v", driver, err)
			continue
		}
		if string(cfg.Persistence.Database.Driver) != driver {
			t.Errorf("wrong driver for %s", driver)
		}
		if driver == "mysql" && !cfg.Persistence.Database.MySQLOptions.RequireTLS {
			t.Error("MySQL TLS not required by default")
		}
		if driver != "sqlite" && strings.Contains(cfg.PrintConfig(), "example.com") {
			t.Error("database DSN visible")
		}
	}
}

func TestUploads(t *testing.T) {
	t.Parallel()
	env := map[string]string{tokenEnv: testToken, postgresEnv: "db"}
	const prefix = "TRAINSINK_PERSISTENCE_UPLOADS_"
	env[prefix+"DRIVER"] = "unknown"
	if _, err := load(env); err == nil {
		t.Error("accepted unknown uploads driver")
	}
	delete(env, prefix+"DRIVER")
	for key, value := range map[string]string{"MAX_BYTES": "0", "FILESYSTEM_DIRECTORY": " "} {
		env[prefix+key] = value
		if _, err := load(env); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
		delete(env, prefix+key)
	}
}

func TestS3Uploads(t *testing.T) {
	t.Parallel()
	const prefix = "TRAINSINK_PERSISTENCE_UPLOADS_S3_"
	env := map[string]string{tokenEnv: testToken, postgresEnv: "db", "TRAINSINK_PERSISTENCE_UPLOADS_DRIVER": "s3", prefix + "BUCKET": testBucket}
	if _, err := load(env); err != nil {
		t.Errorf("S3 without static credentials: %v", err)
	}
	for key, value := range map[string]string{"BUCKET": " ", "REGION": " ", "ACCESS_KEY": testAccess, "SECRET_KEY": testSecret, "PART_SIZE": "5242879", "CONCURRENCY": "0"} {
		env[prefix+key] = value
		if _, err := load(env); err == nil {
			t.Errorf("accepted invalid S3 %s", key)
		}
		delete(env, prefix+key)
		env[prefix+"BUCKET"] = testBucket
	}
	env[prefix+"CONCURRENCY"] = "33"
	if _, err := load(env); err == nil {
		t.Error("accepted excessive concurrency")
	}
	delete(env, prefix+"CONCURRENCY")
	const maxBytes = "TRAINSINK_PERSISTENCE_UPLOADS_MAX_BYTES"
	env[maxBytes] = "167772160001"
	if _, err := load(env); err == nil {
		t.Error("accepted upload limit requiring more than 10000 parts")
	}
	env[maxBytes] = "167772160000"
	env[prefix+"ACCESS_KEY"] = testAccess
	env[prefix+"SECRET_KEY"] = testSecret
	env[prefix+"ENDPOINT"] = "https://example.com"
	env[prefix+"PATH_STYLE"] = "true"
	env[prefix+"CONCURRENCY"] = "1"
	cfg, err := load(env)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Persistence.Uploads.S3Options
	if cfg.Persistence.Uploads.Driver != config.UploadsDriverS3 || s.Bucket != testBucket || s.Endpoint != "https://example.com" || s.Concurrency != 1 || !s.PathStyle || s.AccessKey != testAccess || s.SecretKey != testSecret {
		t.Error("unexpected S3 configuration")
	}
	if strings.Contains(cfg.PrintConfig(), testAccess) || strings.Contains(cfg.PrintConfig(), testSecret) {
		t.Error("S3 credentials visible")
	}
}
