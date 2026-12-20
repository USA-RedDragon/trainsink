package config_test

import "testing"

func TestListenerSettings(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{"TRAINSINK_METRICS_", "TRAINSINK_PPROF_"} {
		env := map[string]string{tokenEnv: testToken, postgresEnv: "db", prefix + "ENABLED": "true", prefix + "TRUSTED_PROXIES": "127.0.0.1,2001:db8::/32"}
		if _, err := load(env); err != nil {
			t.Fatal(err)
		}
		for name, value := range map[string]string{"BIND": " ", "PORT": "0", "TRUSTED_PROXIES": "invalid"} {
			env[prefix+name] = value
			if _, err := load(env); err == nil {
				t.Errorf("accepted %s%s=%q", prefix, name, value)
			}
			delete(env, prefix+name)
		}
	}
}
