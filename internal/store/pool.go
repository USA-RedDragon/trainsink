package store

import (
	"context"
	"errors"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Postgres backs the service with the trainmetrics schema.
type Postgres struct{ pool *pgxpool.Pool }

// NewPostgres wraps an existing connection pool.
func NewPostgres(pool *pgxpool.Pool) *Postgres { return &Postgres{pool: pool} }

// Close releases all pool connections.
func (p *Postgres) Close() { p.pool.Close() }

// Ready verifies the connection and the required heartbeat column.
func (p *Postgres) Ready(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `SELECT last_point_at FROM public.runs LIMIT 0`)
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok && pg.Code == "42703" {
		return ErrSchema
	}
	return err
}

// Open builds a pool without logging connection credentials.
func Open(ctx context.Context, c config.DB) (*Postgres, error) {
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
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return NewPostgres(pool), nil
}
