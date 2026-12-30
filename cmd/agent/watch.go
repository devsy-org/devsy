package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/workspace"
)

type Reader struct {
	flags *flags.GlobalFlags
}

func NewReader(globalFlags *flags.GlobalFlags) Reader {
	return Reader{flags: globalFlags}
}

func (r Reader) Tasks(ctx context.Context, workspaceContext, id string) ([]View, error) {
	c := client{
		helper:     config.ContainerDevsyHelperLocation,
		workspaces: localTaskExecutor{context: workspaceContext, provider: r.flags.Provider},
	}
	states, err := c.list(ctx, id)
	if err != nil {
		return nil, err
	}
	return wrap(id, states), nil
}

type localTaskExecutor struct {
	context, provider string
}

func (e localTaskExecutor) Exec(ctx context.Context, id string, streams batch.Streams) error {
	result, err := workspace.ExecOneShot(ctx, workspace.ExecOneShotOptions{
		Context:       e.context,
		Provider:      e.provider,
		WorkspaceName: id,
		LocalOnly:     true,
		Command:       []string{"sh", "-s"},
		Stdin:         strings.NewReader(streams.Script),
		Stdout:        streams.Stdout,
		Stderr:        streams.Stderr,
	})
	if err != nil {
		return err
	}
	if result.TimedOut {
		return context.DeadlineExceeded
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("agent task status exited with code %d", result.ExitCode)
	}
	return nil
}
