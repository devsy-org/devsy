package agent

import (
	"errors"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/pkg/provider"
)

func ReadWorkspaceIDLabels(workspace *provider.Workspace, agentDir string) ([]string, error) {
	info, err := ReadExistingAgentWorkspaceInfo(agentDir, workspace.Context, workspace.ID)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrFindAgentHomeDir) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workspace identity: %w", err)
	}
	if len(info.ExecIDLabels) > 0 && !matchesWorkspace(info.Workspace, workspace) {
		return nil, errors.New(
			"saved agent identity does not match the workspace; run workspace up first",
		)
	}
	return info.ExecIDLabels, nil
}

func matchesWorkspace(saved, current *provider.Workspace) bool {
	return saved != nil && saved.UID == current.UID &&
		saved.ID == current.ID && saved.Context == current.Context
}
