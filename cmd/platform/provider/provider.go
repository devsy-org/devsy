package provider

import (
	"os"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/cmd/platform/provider/create"
	"github.com/devsy-org/devsy/cmd/platform/provider/get"
	"github.com/devsy-org/devsy/cmd/platform/provider/list"
	"github.com/devsy-org/devsy/cmd/platform/provider/update"
	"github.com/devsy-org/devsy/cmd/platform/provider/watch"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/spf13/cobra"
)

// NewPlatformProviderCmd creates a new cobra command.
func NewPlatformProviderCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &cobra.Command{
		Use:    "provider",
		Short:  "Devsy Platform provider commands",
		Args:   cobra.NoArgs,
		Hidden: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			applyEnvOverrides(globalFlags)
			if os.Getenv(config.EnvUI) == config.BoolTrue {
				markAgentExecuted(cmd)
			}
		},
	}

	c.AddCommand(list.NewCmd(globalFlags))
	c.AddCommand(watch.NewCmd(globalFlags))
	c.AddCommand(create.NewCmd(globalFlags))
	c.AddCommand(get.NewCmd(globalFlags))
	c.AddCommand(update.NewCmd(globalFlags))
	c.AddCommand(NewHealthCmd(globalFlags))

	c.AddCommand(NewUpCmd(globalFlags))
	c.AddCommand(NewStopCmd(globalFlags))
	c.AddCommand(NewSshCmd(globalFlags))
	c.AddCommand(NewStatusCmd(globalFlags))
	c.AddCommand(NewDeleteCmd(globalFlags))
	c.AddCommand(NewRebuildCmd(globalFlags))
	return c
}

func applyEnvOverrides(globalFlags *flags.GlobalFlags) {
	// This hook replaces the root pre-run, so the parsed level is applied here.
	if err := log.SetLevel(globalFlags.LogLevel); err != nil {
		log.Fatalf("%v", err)
	}

	if (globalFlags.Config == "" || globalFlags.Config == client.DefaultCacheConfig) &&
		os.Getenv("DEVSY_CONFIG") != "" {
		globalFlags.Config = os.Getenv(platform.ConfigEnv)
	}
}

func markAgentExecuted(cmd *cobra.Command) {
	cmd.VisitParents(func(c *cobra.Command) {
		if c.Name() != config.BinaryName {
			return
		}
		if c.Annotations == nil {
			c.Annotations = map[string]string{}
		}
		c.Annotations[config.AgentExecutedAnnotation] = config.BoolTrue
	})
}
