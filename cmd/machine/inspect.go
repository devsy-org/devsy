package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type InspectCmd struct {
	*flags.GlobalFlags
}

func NewInspectCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &InspectCmd{
		GlobalFlags: flags,
	}
	inspectCmd := &cobra.Command{
		Use:   "inspect",
		Short: "Inspect a machine",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
	}

	return inspectCmd
}

func (cmd *InspectCmd) Run(ctx context.Context, args []string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	machineClient, err := workspace.GetMachine(devsyConfig, args)
	if err != nil {
		return err
	}
	p, err := provider.LoadProviderConfig(devsyConfig.DefaultContext, machineClient.Provider())
	if err != nil {
		return err
	}

	// The machine config only has a JSON form, so text and json print the same
	// document. The format is still validated like every other command.
	if _, err := output.ResolveMode(cmd.ResultFormat); err != nil {
		return err
	}

	machineConfig := machineClient.MachineConfig()
	definitions := make(config.OptionDefinitions)
	maps.Copy(definitions, p.Options)
	maps.Copy(definitions, devsyConfig.DynamicProviderOptionDefinitions(machineClient.Provider()))
	maskMachineOptions(machineConfig, &provider.ProviderConfig{Options: definitions})

	out, err := json.MarshalIndent(machineConfig, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(out)) //nolint:forbidigo // CLI stdout output

	return nil
}

// maskMachineOptions redacts sensitive option values on the machine config before it is
// printed.
func maskMachineOptions(machineConfig *provider.Machine, p *provider.ProviderConfig) {
	for k := range machineConfig.Provider.Options {
		optConfig := p.Options[k]
		if optConfig != nil && optConfig.Hidden {
			delete(machineConfig.Provider.Options, k)
			continue
		}

		if optConfig == nil || optConfig.Password {
			opt := machineConfig.Provider.Options[k]
			opt.Value = "***"
			machineConfig.Provider.Options[k] = opt
		}
	}
}
