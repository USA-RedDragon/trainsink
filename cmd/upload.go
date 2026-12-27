package cmd

import (
	"github.com/USA-RedDragon/configulator/v2"
	cpflag "github.com/USA-RedDragon/configulator/v2/flags/pflag"
	"github.com/USA-RedDragon/trainsink/internal/checkpoint"
	"github.com/goccy/go-yaml"
	"github.com/spf13/cobra"
)

func uploadCommand() *cobra.Command {
	c := configulator.New(checkpoint.ConfigSchema()).WithEnvironmentVariables(&configulator.EnvironmentVariableOptions{Prefix: "TRAINSINK_", Separator: "_"}).WithFile(&configulator.FileOptions{Decoders: configulator.Decoders{".yaml": yaml.Unmarshal, ".yml": yaml.Unmarshal}})
	command := &cobra.Command{Use: "upload-checkpoint", Short: "Upload and verify a checkpoint for an existing run", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := c.Load()
		if err != nil {
			return checkpoint.ErrConfiguration
		}
		return checkpoint.Upload(cmd.Context(), cfg)
	}}
	cpflag.Bind(c, command.Flags(), checkpoint.ConfigPFlagHooks(), nil)
	return command
}
