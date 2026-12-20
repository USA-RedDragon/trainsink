package cmd_test

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/USA-RedDragon/configulator/v2"
	"github.com/USA-RedDragon/trainsink/cmd"
	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

func TestDualStack(t *testing.T) {
	t.Parallel()
	cfg, err := configulator.New(config.ConfigSchema()).Default()
	if err != nil {
		t.Fatal(err)
	}
	const wildcard = "[::]"
	if cfg.HTTP.Bind != wildcard || cfg.Metrics.Bind != wildcard || cfg.PProf.Bind != wildcard || cfg.Metrics.Enabled || cfg.PProf.Enabled || cfg.Metrics.Port != 9000 || cfg.PProf.Port != 6060 {
		t.Fatal("incorrect listener defaults")
	}
	cfg.HTTP.DrainDelay = 0
	cfg.HTTP.Port = 0
	cfg.Metrics.Port = 0
	cfg.PProf.Port = 0
	cfg.Metrics.Enabled = true
	cfg.PProf.Enabled = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	addrs, done, err := cmd.Start(ctx, &cfg, web.New(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{"/healthz", "/metrics", "/debug/pprof/"} {
		_, port, err := net.SplitHostPort(addrs[i])
		if err != nil {
			t.Fatal(err)
		}
		for _, ip := range []string{"127.0.0.1", "::1"} {
			requestStatus(t, net.JoinHostPort(ip, port), path, http.StatusOK)
		}
	}
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
