package store

import (
	"context"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store/query"
)

// Store checks readiness and commits each batch as a unit.
type Store interface {
	Ready(context.Context) error
	Write(context.Context, []Iteration) (int64, error)
	Checkpoints(context.Context, string, CheckpointName) (*CheckpointRun, error)
	Close()
}

// New opens the configured database driver.
func New(cfg *config.Config) (Store, error) {
	db, err := openDatabase(cfg.Persistence.Database)
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	if cfg.Persistence.Database.Driver == config.DatabaseDriverSQLite {
		sqlDB.SetMaxOpenConns(1)
	}
	return &database{q: query.Use(db), driver: cfg.Persistence.Database.Driver, pool: sqlDB}, nil
}
