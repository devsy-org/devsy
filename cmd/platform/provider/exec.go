package provider

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/devsy-org/devsy/pkg/platform/remotecommand"
	"github.com/spf13/cobra"
)

type dialAndExecuteParams struct {
	configPath string
	action     string
	envFlags   url.Values
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
}

func newDialActionCmd(
	globalFlags *flags.GlobalFlags,
	action, short, envFlagName string,
) *cobra.Command {
	return &cobra.Command{
		Hidden: true,
		Use:    action,
		Short:  short,
		Args:   cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return dialAndExecute(cobraCmd.Context(), dialAndExecuteParams{
				configPath: globalFlags.Config,
				action:     action,
				envFlags:   platform.OptionsFromEnv(envFlagName),
				stdin:      os.Stdin,
				stdout:     os.Stdout,
				stderr:     os.Stderr,
			})
		},
	}
}

// dialAndExecute finds the current workspace, dials the given sub-resource
// action on it, and streams the resulting connection through stdin/stdout/stderr.
func dialAndExecute(ctx context.Context, params dialAndExecuteParams) error {
	baseClient, err := client.InitClientFromPath(ctx, params.configPath)
	if err != nil {
		return err
	}

	info, err := platform.GetWorkspaceInfoFromEnv()
	if err != nil {
		return err
	}
	opts := platform.FindInstanceOptions{UID: info.UID, ProjectName: info.ProjectName}
	workspace, err := platform.FindInstance(ctx, baseClient, opts)
	if err != nil {
		return err
	} else if workspace == nil {
		return fmt.Errorf("couldn't find workspace")
	}

	conn, err := platform.DialInstance(baseClient, workspace, params.action, params.envFlags)
	if err != nil {
		return err
	}

	_, err = remotecommand.ExecuteConn(
		ctx,
		conn,
		remotecommand.Streams{Stdin: params.stdin, Stdout: params.stdout, Stderr: params.stderr},
	)
	if err != nil {
		return fmt.Errorf("error executing: %w", err)
	}

	return nil
}
