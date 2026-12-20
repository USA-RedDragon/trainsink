package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/USA-RedDragon/configulator/v2"
	cpflag "github.com/USA-RedDragon/configulator/v2/flags/pflag"
	"github.com/USA-RedDragon/trainsink/cmd"
	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/goccy/go-yaml"
)

func main() {
	version := "dev"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}
	root := cmd.NewCommand(version)
	c := configulator.New(config.ConfigSchema()).WithEnvironmentVariables(&configulator.EnvironmentVariableOptions{Prefix: "TRAINSINK_", Separator: "_"}).WithFile(&configulator.FileOptions{
		Search: []string{"config.yaml"}, Decoders: configulator.Decoders{".yaml": yaml.Unmarshal, ".yml": yaml.Unmarshal},
	})
	cpflag.Bind(c, root.Flags(), config.ConfigPFlagHooks(), nil)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := root.ExecuteContext(c.WithContext(ctx))
	stop()
	if err != nil {
		slog.Error("trainsink failed", "error", err)
		os.Exit(1)
	}
}
