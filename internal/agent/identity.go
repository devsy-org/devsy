package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func IsLocalDockerWorkspace(info *provider.AgentWorkspaceInfo) bool {
	return info.Agent.IsDockerDriver() && info.Agent.Local == config.BoolTrue &&
		info.Workspace.Source.Container == ""
}

func ReadInitialAttachment(request *provider.AgentWorkspaceInfo) (string, error) {
	ws := request.Workspace
	saved, err := readAttachmentRecord(ws, request.Agent.DataPath)
	if err != nil {
		return "", err
	}
	if !matchesWorkspace(saved.Workspace, ws) || saved.Workspace.Source.Container == "" {
		return "", nil
	}
	if saved.AttachedContainerID == "" && saved.LastDevContainerConfig != nil {
		return "", unrecordedAttachmentError(ws)
	}
	return saved.AttachedContainerID, nil
}

func readAttachmentRecord(
	ws *provider.Workspace,
	agentDir string,
) (*provider.AgentWorkspaceInfo, error) {
	dir, err := resolveAgentWorkspaceDir(agentDir, ws.Context, ws.ID, false)
	if errors.Is(err, ErrFindAgentHomeDir) {
		return &provider.AgentWorkspaceInfo{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve attachment directory: %w", err)
	}
	saved, err := ParseAgentWorkspaceInfo(filepath.Join(dir, provider.WorkspaceConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return &provider.AgentWorkspaceInfo{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read attachment record: %w", err)
	}
	return saved, nil
}

func unrecordedAttachmentError(ws *provider.Workspace) error {
	return fmt.Errorf(
		"missing Docker attachment result and no record of the attached container; "+
			"check that container %[2]q is the one you want, then run "+
			"'devsy workspace delete %[1]s --context %[3]s --force' (leaves the container running) and "+
			"'devsy workspace up %[1]s --context %[3]s --source container:%[2]s'",
		ws.ID, ws.Source.Container, shellescape.Quote(ws.Context),
	)
}

func PinAttachment(
	ctx context.Context,
	info *provider.AgentWorkspaceInfo,
	find func(context.Context) (*devcconfig.ContainerDetails, error),
) (bool, error) {
	if !isLocalDockerAttachment(info) || info.AttachedContainerID != "" {
		return false, nil
	}
	details, err := find(ctx)
	if err != nil || details == nil {
		return false, err
	}
	info.AttachedContainerID = details.ID
	info.LifecycleContainerID = details.ID
	if err := PersistAgentWorkspaceInfo(info); err != nil {
		return false, fmt.Errorf("record attached container: %w", err)
	}
	return true, nil
}

func isLocalDockerAttachment(info *provider.AgentWorkspaceInfo) bool {
	return info.Agent.IsDockerDriver() && info.Agent.Local == config.BoolTrue &&
		info.Workspace.Source.Container != ""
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
