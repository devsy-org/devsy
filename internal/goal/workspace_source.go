package goal

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

const workspaceGit = "git -c safe.directory='*' "

type WorkspaceAccess struct {
	Context string
	Exec    func(context.Context, string, batch.Streams) error
}

func (w WorkspaceAccess) Repository(
	ctx context.Context,
	state, name string,
) (repo, origin string, err error) {
	var out bytes.Buffer
	if err := w.Exec(ctx, name, batch.Streams{
		Script: workspaceGit + "config --get remote.origin.url || test $? = 1\n",
		Stdout: &out,
	}); err != nil {
		return "", "", fmt.Errorf("read Git origin from workspace %s: %w", name, err)
	}
	raw := strings.TrimSuffix(out.String(), "\n")
	origin = repositoryKey(raw)
	if origin == "" {
		contextName, err := w.contextName()
		if err != nil {
			return "", "", err
		}
		origin = "workspace:" + contextName + "/" + name
	}
	repo, err = openRepository(ctx, state, origin)
	return repo, origin, err
}

func (w WorkspaceAccess) contextName() (string, error) {
	if w.Context != "" {
		return w.Context, nil
	}
	cfg, err := config.LoadConfig("", "")
	if err != nil {
		return "", err
	}
	return cfg.DefaultContext, nil
}

func (w WorkspaceAccess) trustKey(name string) (string, error) {
	contextName, err := w.contextName()
	if err != nil {
		return "", err
	}
	workspace, err := provider.LoadWorkspaceConfig(contextName, name)
	if err != nil {
		return "", fmt.Errorf("load workspace %s: %w", name, err)
	}
	key := trust.Key(workspace.Source)
	if key == "" {
		return "", fmt.Errorf("workspace %s has no source that can be trusted", name)
	}
	return key, nil
}

func (w WorkspaceAccess) head(ctx context.Context, repo, name string) (string, error) {
	refs, err := ReceiveBundle(ctx, repo, func(out io.Writer) error {
		return w.Exec(ctx, name, batch.Streams{
			Script: workspaceGit + "bundle create --quiet - HEAD\n",
			Stdout: out,
		})
	})
	if err != nil {
		return "", fmt.Errorf("bring the checked-out commit from workspace %s: %w", name, err)
	}
	return workspaceCommit(refs)
}
