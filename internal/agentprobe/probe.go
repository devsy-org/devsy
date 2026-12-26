package agentprobe

import (
	"bytes"
	"context"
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

func Working(ctx context.Context, workspaces Executor, workspace string) string {
	if workspaces == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stdout bytes.Buffer
	_ = workspaces.Exec(ctx, workspace, batch.Streams{
		Script: "exec " + config.ContainerDevsyHelperLocation +
			" internal agent-task status </dev/null\n",
		Stdout: &stdout, Stderr: io.Discard,
	})
	reply, err := agenttask.ReadReply(stdout.Bytes())
	if err != nil {
		return ""
	}
	for _, task := range reply.Tasks {
		if task.Active() {
			return task.Name
		}
	}
	return ""
}
