package workspace

import (
	"context"
	"fmt"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/cmd/platform/cmdutil"
	platformflags "github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/client/proxycmd"
	"github.com/devsy-org/devsy/pkg/config"
	cliflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/spf13/cobra"
)

// NewWorkspaceCmd builds the 'devsy platform workspace' parent command for managing
// Platform workspaces.
func NewWorkspaceCmd(globalFlags *platformflags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Manage Devsy Platform workspaces",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(NewListCmd(globalFlags))
	cmd.AddCommand(NewCreateCmd(globalFlags))
	cmd.AddCommand(NewUpdateCmd(globalFlags))
	cmd.AddCommand(NewImportCmd(globalFlags))
	cmd.AddCommand(NewRebuildCmd(globalFlags))
	cmd.AddCommand(NewSleepCmd(globalFlags))
	cmd.AddCommand(NewWakeupCmd(globalFlags))
	cmd.AddCommand(NewWatchCmd(globalFlags))
	return cmd
}

type proxyWorkspaceActionSpec struct {
	use           string
	short         string
	instanceUsage string
	globalFlags   *platformflags.GlobalFlags
	selectCommand func(*provider.ProviderConfig) types.StrArray
}

func newProxyWorkspaceActionCmd(spec proxyWorkspaceActionSpec) *cobra.Command {
	var host, instance string
	c := &cobra.Command{
		Use:    spec.use,
		Short:  spec.short,
		Hidden: true,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			devsyConfig, prov, err := cmdutil.FindPlatformProvider(
				cobraCmd.Context(),
				spec.globalFlags.Context,
				spec.globalFlags.Provider,
				host,
			)
			if err != nil {
				return err
			}

			return proxycmd.RunAndPrint(cobraCmd.Context(), proxycmd.Options{
				Command:     spec.selectCommand(prov),
				DevsyConfig: devsyConfig,
				Provider:    prov,
				ExtraOptions: map[string]config.OptionValue{
					platform.WorkspaceInstanceEnv: {Value: instance},
				},
			})
		},
	}

	cliflags.Add(c, cliflags.String(&host, names.Host, "", "The platform instance to use"))
	_ = c.MarkFlagRequired(names.Host)
	platformflags.BindEnv(c.Flags(), names.Host)
	cliflags.Add(c, cliflags.String(&instance, names.Instance, "", spec.instanceUsage))
	_ = c.MarkFlagRequired(names.Instance)

	return c
}

func addProjectHostFlags(c *cobra.Command, project, host *string) {
	cliflags.Add(c, cliflags.String(project, names.Project, "", "The project to use"))
	_ = c.MarkFlagRequired(names.Project)
	platformflags.BindEnv(c.Flags(), names.Project)
	cliflags.Add(c, cliflags.String(host, names.Host, "", "The platform instance to use"))
	_ = c.MarkFlagRequired(names.Host)
	platformflags.BindEnv(c.Flags(), names.Host)
}

type targetWorkspaceRequest struct {
	contextName string
	host        string
	projectName string
	args        []string
}

func resolveTargetWorkspace(
	ctx context.Context,
	req targetWorkspaceRequest,
) (client.Client, *managementv1.DevsyWorkspaceInstance, error) {
	if len(req.args) == 0 {
		return nil, nil, fmt.Errorf("provide a workspace name")
	}
	targetWorkspace := req.args[0]

	devsyConfig, err := config.LoadConfig(req.contextName, "")
	if err != nil {
		return nil, nil, err
	}

	baseClient, err := platform.InitClientFromHost(ctx, devsyConfig, req.host)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve host %q: %w", req.host, err)
	}

	opts := platform.FindInstanceOptions{Name: targetWorkspace, ProjectName: req.projectName}
	workspaceInstance, err := platform.FindInstance(ctx, baseClient, opts)
	if err != nil {
		return nil, nil, err
	}
	if workspaceInstance == nil {
		return nil, nil, fmt.Errorf(
			"workspace %q not found in project %q",
			targetWorkspace,
			req.projectName,
		)
	}

	return baseClient, workspaceInstance, nil
}
