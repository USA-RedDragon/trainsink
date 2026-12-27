// Package cmd wires the service to its command line.
package cmd

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/USA-RedDragon/configulator/v2"
	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
	"github.com/lmittmann/tint"
	"github.com/spf13/cobra"
)

const (
	headerTimeout   = 5 * time.Second
	readTimeout     = 10 * time.Second
	responseTimeout = 35 * time.Second
	idleTimeout     = time.Minute
	cleanupTimeout  = 16 * time.Second
)

// NewCommand returns the root command.
func NewCommand(version string) *cobra.Command {
	root := &cobra.Command{Use: "trainsink", Version: version, Args: cobra.NoArgs, RunE: runRoot, SilenceUsage: true, SilenceErrors: true, DisableAutoGenTag: true}
	root.AddCommand(uploadCommand())
	return root
}

func runRoot(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	c, err := configulator.FromContext[config.Config](ctx)
	if err != nil {
		return err
	}
	cfg, err := c.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return err
	}
	slog.SetDefault(slog.New(tint.NewTextHandler(os.Stdout, &tint.Options{Level: level, NoColor: true})))
	slog.Info("trainsink", "version", cmd.Version, "config", cfg.PrintConfig())
	db, err := store.New(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	objects, err := storage.New(ctx, cfg.Persistence.Uploads)
	if err != nil {
		return fmt.Errorf("open artifact storage: %w", err)
	}
	_, done, err := start(ctx, cfg, web.NewWithStorage(db, cfg.Tokens, objects))
	if err != nil {
		return err
	}
	return <-done
}
