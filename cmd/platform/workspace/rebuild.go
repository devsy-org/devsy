package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/platform/remotecommand"
	"github.com/spf13/cobra"
)

// RebuildCmd holds the cmd flags.
type RebuildCmd struct {
	*flags.GlobalFlags

	Project string
	Host    string
}

// NewRebuildCmd creates a new command.
func NewRebuildCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &RebuildCmd{
		GlobalFlags: globalFlags,
	}
	c := &cobra.Command{
		Use:   "rebuild",
		Short: "Rebuild a workspace",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
	}

	addProjectHostFlags(c, &cmd.Project, &cmd.Host)
	return c
}

func (cmd *RebuildCmd) Run(ctx context.Context, args []string) error {
	baseClient, workspace, err := resolveTargetWorkspace(ctx, targetWorkspaceRequest{
		contextName: cmd.Context,
		host:        cmd.Host,
		projectName: cmd.Project,
		args:        args,
	})
	if err != nil {
		return err
	}

	return execRebuild(ctx, baseClient, workspace)
}

func execRebuild(
	ctx context.Context,
	baseClient client.Client,
	workspace *managementv1.DevsyWorkspaceInstance,
) error {
	opts := struct {
		Recreate bool `json:"recreate"`
	}{Recreate: true}
	rawOpts, err := json.Marshal(opts)
	if err != nil {
		return err
	}
	values := url.Values{"options": []string{string(rawOpts)}, "cliMode": []string{"true"}}
	conn, err := platform.DialInstance(baseClient, workspace, "up", values)
	if err != nil {
		return err
	}

	_, err = remotecommand.ExecuteConn(
		ctx,
		conn,
		remotecommand.Streams{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr},
	)
	if err != nil {
		return fmt.Errorf("error executing: %w", err)
	}

	return nil
}
