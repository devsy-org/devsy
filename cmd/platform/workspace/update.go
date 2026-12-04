package workspace

import (
	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/spf13/cobra"
)

// NewUpdateCmd creates a new command.
func NewUpdateCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return newProxyWorkspaceActionCmd(proxyWorkspaceActionSpec{
		use:           "update",
		short:         "Update workspace instance",
		instanceUsage: "The workspace instance to update",
		globalFlags:   globalFlags,
		selectCommand: func(prov *provider.ProviderConfig) types.StrArray {
			return prov.Exec.Proxy.Update.Workspace
		},
	})
}
