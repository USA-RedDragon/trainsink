package store

import (
	"context"
	"fmt"

	"github.com/USA-RedDragon/trainsink/internal/config"
)

// Store checks readiness and commits each batch as a unit.
type Store interface {
	Ready(context.Context) error
	Write(context.Context, []Iteration) (int64, error)
	Close()
}

// New opens the configured database driver.
func New(cfg *config.Config) (Store, error) {
	switch cfg.Persistence.Database.Driver {
	case config.DatabaseDriverPostgres:
		return newPostgres(cfg.Persistence.Database.PostgresOptions)
	default:
		return nil, fmt.Errorf("unknown database driver: %s", cfg.Persistence.Database.Driver)
	}
}
