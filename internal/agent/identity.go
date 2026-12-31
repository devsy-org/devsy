package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func IsLocalDockerWorkspace(info *provider.AgentWorkspaceInfo) bool {
	return info.Agent.IsDockerDriver() && info.Agent.Local == config.BoolTrue &&
		info.Workspace.Source.Container == ""
}

func ValidateInitialAttachment(request *provider.AgentWorkspaceInfo) error {
	ws := request.Workspace
	dir, err := resolveAgentWorkspaceDir(request.Agent.DataPath, ws.Context, ws.ID, false)
	if errors.Is(err, ErrFindAgentHomeDir) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve attachment directory: %w", err)
	}
	saved, err := ParseAgentWorkspaceInfo(filepath.Join(dir, provider.WorkspaceConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read attachment record: %w", err)
	}
	if matchesWorkspace(saved.Workspace, ws) && saved.Workspace.Source.Container != "" &&
		saved.LastDevContainerConfig != nil {
		return errors.New("missing Docker attachment result; restore it or use a new workspace ID")
	}
	return nil
}

func ValidateRestartLabels(request *provider.AgentWorkspaceInfo) error {
	if !IsLocalDockerWorkspace(request) {
		return nil
	}
	saved, err := readWorkspaceIdentity(request.Workspace, request.Agent.DataPath)
	if err != nil || saved == nil {
		return err
	}
	if !matchesWorkspace(saved.Workspace, request.Workspace) || !IsLocalDockerWorkspace(saved) {
		return nil
	}
	return checkRestartLabels(saved.ExecIDLabels, request)
}

func checkRestartLabels(saved []string, request *provider.AgentWorkspaceInfo) error {
	if len(saved) == 0 && request.LifecycleContainerID == "" {
		return nil
	}
	if !sameLabels(saved, request.CLIOptions.IDLabels) {
		return errors.New(
			"keep the original --id-label options (none by default) or use a different workspace ID",
		)
	}
	return nil
}

func sameLabels(saved, requested []string) bool {
	if len(saved) != len(requested) {
		return false
	}
	if slices.Equal(saved, requested) {
		return true
	}
	slices.Sort(saved)
	return slices.Equal(saved, slices.Sorted(slices.Values(requested)))
}

func readWorkspaceIdentity(
	workspace *provider.Workspace,
	agentDir string,
) (*provider.AgentWorkspaceInfo, error) {
	info, err := ReadExistingAgentWorkspaceInfo(agentDir, workspace.Context, workspace.ID)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrFindAgentHomeDir) {
		return info, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workspace identity: %w", err)
	}
	return info, nil
}

func ReadWorkspaceIDLabels(workspace *provider.Workspace, agentDir string) ([]string, error) {
	info, err := readWorkspaceIdentity(workspace, agentDir)
	if err != nil || info == nil {
		return nil, err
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
