package machine

import (
	"context"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// CreateCmd holds the configuration.
type CreateCmd struct {
	*flags.GlobalFlags

	ProviderOptions []string
}

// NewCreateCmd creates a new create command.
func NewCreateCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &CreateCmd{
		GlobalFlags: flags,
	}
	createCmd := &cobra.Command{
		Use:   "create [name]",
		Short: "Create a machine",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
	}
	cliflags.Add(
		createCmd,
		cliflags.StringSlice(
			&cmd.ProviderOptions,
			names.ProviderOption,
			[]string{},
			"Provider option in the form KEY=VALUE",
		),
	)
	return createCmd
}

// Run runs the command logic.
func (cmd *CreateCmd) Run(ctx context.Context, args []string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	created := len(args) > 0 &&
		!provider.MachineExists(devsyConfig.DefaultContext, workspace.ToID(args[0]))

	machineClient, err := workspace.ResolveMachine(
		devsyConfig,
		args,
		cmd.ProviderOptions,
	)
	if err != nil {
		return err
	}

	err = machineClient.Create(ctx)
	if err != nil {
		if created {
			forgetMissingMachine(
				context.WithoutCancel(ctx),
				devsyConfig.DefaultContext,
				machineClient,
			)
		}
		return err
	}

	return nil
}

func forgetMissingMachine(ctx context.Context, contextName string, machine client.Client) {
	machineClient, ok := machine.(client.MachineClient)
	if !ok {
		return
	}
	status, err := machineClient.Status(ctx, client.StatusOptions{})
	if err != nil || status != client.StatusNotFound {
		log.Warnf(
			"machine %s may exist at the provider, so it stays listed; remove it with 'devsy machine delete %s'",
			machineClient.Machine(),
			machineClient.Machine(),
		)
		return
	}
	if err := clientimplementation.DeleteMachineFolder(
		contextName,
		machineClient.Machine(),
	); err != nil {
		log.Warnf("remove machine %s: %v", machineClient.Machine(), err)
	}
}
