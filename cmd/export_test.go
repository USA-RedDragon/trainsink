package cmd

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

func Start(ctx context.Context, cfg *config.Config, api *web.Handler) ([]string, <-chan error, error) {
	return start(ctx, cfg, api)
}
func ClientAddress(r *http.Request, networks []netip.Prefix) netip.Addr {
	return clientAddress(r, networks)
}
