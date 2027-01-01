package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type addressesCmd struct {
	*flags.GlobalFlags
}

func NewAddressesCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &addressesCmd{GlobalFlags: globalFlags}
	command := &cobra.Command{
		Use:   "addresses [workspace-name]",
		Short: "List the local web addresses of started workspaces",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.run(cobraCmd.Context(), cobraCmd.OutOrStdout(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}
	command.AddCommand(newTrustCmd(globalFlags), newUntrustCmd(globalFlags))
	return command
}

func (cmd *addressesCmd) run(ctx context.Context, out io.Writer, args []string) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	addresses, err := cmd.addresses(ctx)
	if err != nil {
		return err
	}
	if len(args) == 1 {
		addresses = selectAddresses(addresses, args[0])
		if len(addresses) == 0 {
			return fmt.Errorf("%w: %q has no address, start it with 'devsy workspace up %s'",
				clierr.ErrWorkspaceNotRunning, args[0], args[0])
		}
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(addresses)
	}
	return printAddresses(out, addresses)
}

func selectAddresses(
	addresses []workspaceaddress.Address,
	selector string,
) []workspaceaddress.Address {
	id := workspace2.ResolveID(selector)
	return slices.DeleteFunc(addresses, func(address workspaceaddress.Address) bool {
		return address.Workspace != selector && address.Workspace != id
	})
}

func (cmd *addressesCmd) addresses(ctx context.Context) ([]workspaceaddress.Address, error) {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, err
	}
	settings, err := workspaceaddress.LoadSettings(devsyConfig)
	if err != nil {
		return nil, err
	}
	registry, err := workspaceaddress.Open()
	if err != nil {
		return nil, err
	}
	records, err := registry.List()
	if err != nil {
		return nil, err
	}
	records = slices.DeleteFunc(records, func(record workspaceaddress.Record) bool {
		return record.Context != devsyConfig.DefaultContext
	})
	addresses := []workspaceaddress.Address{}
	if len(records) == 0 {
		return addresses, nil
	}
	router, err := registry.EnsureRouter(ctx, settings.Port)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		ports := workspaceaddress.SavedPorts(record)
		record.FallbackPort = router.Fallbacks[record.Name]
		addresses = append(addresses, workspaceaddress.Describe(record, router, ports))
	}
	return addresses, nil
}

func printAddresses(out io.Writer, addresses []workspaceaddress.Address) error {
	if len(addresses) == 0 {
		_, err := fmt.Fprintln(out,
			"No workspace addresses. Start a workspace with devsy workspace up <source>.")
		return err
	}
	var rows [][]string
	for _, address := range addresses {
		rows = append(rows, []string{address.Workspace, address.URL, address.FallbackURL})
		for _, port := range address.Ports {
			rows = append(rows, []string{address.Workspace, port.URL, ""})
		}
	}
	_, err := fmt.Fprintln(out, table.Render([]string{"Workspace", "Address", "Fallback"}, rows))
	return err
}
