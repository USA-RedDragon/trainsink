package config_test

import (
	"testing"
	"time"
)

func TestDrainSettings(t *testing.T) {
	t.Parallel()
	env := map[string]string{tokenEnv: testToken, postgresEnv: "db"}
	cfg, err := load(env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.DrainDelay != 5*time.Second || cfg.HTTP.ShutdownTimeout != 2*time.Minute {
		t.Fatal("incorrect shutdown defaults")
	}
	for key, value := range map[string]string{"TRAINSINK_HTTP_DRAIN_DELAY": "-1s", "TRAINSINK_HTTP_SHUTDOWN_TIMEOUT": "0s"} {
		env[key] = value
		if _, err = load(env); err == nil {
			t.Errorf("accepted %s=%s", key, value)
		}
		delete(env, key)
	}
}
