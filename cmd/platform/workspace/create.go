package workspace

import (
	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/spf13/cobra"
)

// NewCreateCmd creates a new command.
func NewCreateCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return newProxyWorkspaceActionCmd(proxyWorkspaceActionSpec{
		use:           "create",
		short:         "Create workspace instance",
		instanceUsage: "The workspace instance to create",
		globalFlags:   globalFlags,
		selectCommand: func(prov *provider.ProviderConfig) types.StrArray {
			return prov.Exec.Proxy.Create.Workspace
		},
	})
}
