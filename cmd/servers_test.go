package cmd_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/USA-RedDragon/trainsink/cmd"
	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

func requestStatus(t *testing.T, addr, path string, want int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Errorf("%s%s: %d, want %d", addr, path, resp.StatusCode, want)
	}
}

func TestSeparateListeners(t *testing.T) {
	t.Parallel()
	var cfg config.Config
	cfg.HTTP.ShutdownTimeout = time.Second
	cfg.HTTP.Bind = "127.0.0.1"
	cfg.Metrics.Bind = cfg.HTTP.Bind
	cfg.PProf.Bind = cfg.HTTP.Bind
	for _, enabled := range []bool{false, true} {
		cfg.Metrics.Enabled = enabled
		cfg.PProf.Enabled = enabled
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		addrs, done, err := cmd.Start(ctx, &cfg, web.New(nil, nil))
		if err != nil {
			t.Fatal(err)
		}
		if (enabled && len(addrs) != 3) || (!enabled && len(addrs) != 1) {
			t.Fatal(addrs)
		}
		for i, addr := range addrs {
			for j, path := range []string{"/healthz", "/metrics", "/debug/pprof/"} {
				want := http.StatusNotFound
				if i == j {
					want = http.StatusOK
				}
				requestStatus(t, addr, path, want)
			}
		}
		cancel()
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestForwardedClient(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.20:9000"
	r.Header.Set("X-Forwarded-For", "192.0.2.9, 198.51.100.8, 2001:db8::2")
	if cmd.ClientAddress(r, nil).String() != "192.0.2.20" {
		t.Fatal("untrusted forwarding header honored")
	}
	networks := []netip.Prefix{netip.MustParsePrefix("192.0.2.20/32"), netip.MustParsePrefix("2001:db8::/32")}
	if cmd.ClientAddress(r, networks).String() != "198.51.100.8" {
		t.Fatal("did not stop at first untrusted hop")
	}
}
