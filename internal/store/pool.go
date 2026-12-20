package store

import (
	"context"
	"errors"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Open builds a pool without logging connection credentials.
func Open(ctx context.Context, c config.DB) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(c.DSN)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL configuration")
	}
	if c.RequireTLS {
		if cfg.ConnConfig.TLSConfig == nil {
			return nil, errors.New("database requires TLS: set sslmode=require or verify-full")
		}
		for _, fallback := range cfg.ConnConfig.Fallbacks {
			if fallback.TLSConfig == nil {
				return nil, errors.New("database requires TLS: plaintext fallback not allowed")
			}
		}
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}
