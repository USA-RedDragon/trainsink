package cmd

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

type listener struct {
	name, bind string
	port       uint16
	handler    http.Handler
	proxies    []string
}

func profiles() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	return mux
}

func withClientAddress(next http.Handler, proxies []string) http.Handler {
	networks := make([]netip.Prefix, 0, len(proxies))
	for _, raw := range proxies {
		if prefix, err := config.ProxyPrefix(raw); err == nil {
			networks = append(networks, prefix)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slog.DebugContext(r.Context(), "diagnostic request", "client", clientAddress(r, networks), "path", r.URL.Path)
		next.ServeHTTP(w, r)
	})
}

func clientAddress(r *http.Request, networks []netip.Prefix) netip.Addr {
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	ip := peer.Addr().Unmap()
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		trusted := false
		for _, prefix := range networks {
			if prefix.Contains(ip) {
				trusted = true
				break
			}
		}
		if !trusted {
			break
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = addr.Unmap()
	}
	return ip
}

func start(ctx context.Context, cfg *config.Config, api *web.Handler) ([]string, <-chan error, error) {
	var active sync.RWMutex
	public := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.RLock()
		defer active.RUnlock()
		api.ServeHTTP(w, r)
	})
	specs := []listener{{name: "api", bind: cfg.HTTP.Bind, port: cfg.HTTP.Port, handler: public}}
	if m := cfg.Metrics; m.Enabled {
		specs = append(specs, listener{"metrics", m.Bind, m.Port, api.Metrics, m.TrustedProxies})
	}
	if p := cfg.PProf; p.Enabled {
		specs = append(specs, listener{"pprof", p.Bind, p.Port, profiles(), p.TrustedProxies})
	}
	listeners := make([]net.Listener, 0, len(specs))
	addrs := make([]string, 0, len(specs))
	var lc net.ListenConfig
	for _, spec := range specs {
		address := net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(spec.bind, "["), "]"), strconv.Itoa(int(spec.port)))
		ln, err := lc.Listen(ctx, "tcp", address)
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			return nil, nil, err
		}
		listeners = append(listeners, ln)
		addrs = append(addrs, ln.Addr().String())
	}
	servers := make([]*http.Server, len(specs))
	errs := make(chan error, len(specs))
	done := make(chan error, 1)
	for i, spec := range specs {
		handler := spec.handler
		if i > 0 {
			handler = withClientAddress(handler, spec.proxies)
		}
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: headerTimeout, ReadTimeout: readTimeout, WriteTimeout: responseTimeout, IdleTimeout: idleTimeout}
		servers[i] = srv
		slog.Info("listening", "address", addrs[i], "server", spec.name)
		go func() { errs <- srv.Serve(listeners[i]) }()
	}
	go func() {
		var err error
		select {
		case err = <-errs:
		case <-ctx.Done():
			api.Drain()
			if cfg.HTTP.DrainDelay > 0 {
				<-time.After(cfg.HTTP.DrainDelay)
			}
		}
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.HTTP.ShutdownTimeout)
		defer cancel()
		shutdownErr := shutdown(stop, servers)
		if shutdownErr != nil {
			// Close interrupts reads, but upload cleanup runs in the request goroutine.
			cleaned := make(chan struct{})
			go func() {
				active.Lock()
				defer active.Unlock()
				close(cleaned)
			}()
			select {
			case <-cleaned:
			case <-time.After(cleanupTimeout):
				slog.Warn("artifact cleanup timed out")
			}
		}
		done <- errors.Join(err, shutdownErr)
	}()
	return addrs, done, nil
}

func shutdown(ctx context.Context, servers []*http.Server) error {
	var group sync.WaitGroup
	errs := make([]error, len(servers))
	for i, srv := range servers {
		group.Go(func() {
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
				errs[i] = err
			}
		})
	}
	group.Wait()
	return errors.Join(errs...)
}
