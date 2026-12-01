package list

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/spf13/cobra"
)

type projectListTarget struct {
	client client.Client
	name   string
}

type projectListFetch[T any] func(context.Context, client.Client, string) (T, error)

func newProjectListCmd(use, short string, run func(context.Context) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context())
		},
	}
}

// config is a getter so the config path is read only after the project check,
// as in the original commands.
func runProjectList[T any](
	ctx context.Context,
	config func() string,
	fetch projectListFetch[T],
) error {
	projectName := os.Getenv(platform.ProjectEnv)
	if projectName == "" {
		return fmt.Errorf("%s environment variable is empty", platform.ProjectEnv)
	}

	baseClient, err := client.InitClientFromPath(ctx, config())
	if err != nil {
		return err
	}

	target := projectListTarget{client: baseClient, name: projectName}
	return writeProjectList(ctx, target, fetch, os.Stdout)
}

func writeProjectList[T any](
	ctx context.Context, target projectListTarget, fetch projectListFetch[T], writer io.Writer,
) error {
	value, err := fetch(ctx, target.client, target.name)
	if err != nil {
		return err
	}

	out, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(writer, string(out))

	return nil
}
