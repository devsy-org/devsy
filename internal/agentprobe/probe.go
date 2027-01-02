package agentprobe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
)

const timeout = 20 * time.Second

type Executor interface {
	Exec(ctx context.Context, id string, streams batch.Streams) error
}

func Default(contextName string) Executor {
	binary, err := os.Executable()
	if err != nil || strings.HasSuffix(binary, ".test") {
		return nil
	}
	return batch.CLIWorkspaces{
		Binary: binary,
		Global: []string{names.FlagValue(names.Context, contextName)},
	}
}

var errNoExecutor = errors.New("no way to reach the workspace")

func Working(ctx context.Context, workspaces Executor, workspace string) string {
	task, _ := ActiveTask(ctx, workspaces, workspace)
	return task
}

func ActiveTask(ctx context.Context, workspaces Executor, workspace string) (string, error) {
	if workspaces == nil {
		return "", errNoExecutor
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stdout bytes.Buffer
	execErr := workspaces.Exec(ctx, workspace, batch.Streams{
		Script: "exec " + config.ContainerDevsyHelperLocation +
			" internal agent-task status </dev/null\n",
		Stdout: &stdout, Stderr: io.Discard,
	})
	reply, err := agenttask.ReadReply(stdout.Bytes())
	if err != nil {
		return "", fmt.Errorf("read agent task status: %w", err)
	}
	for _, task := range reply.Tasks {
		if task.Active() {
			return task.Name, nil
		}
	}
	if execErr != nil {
		return "", fmt.Errorf("run agent task status: %w", execErr)
	}
	return "", nil
}
