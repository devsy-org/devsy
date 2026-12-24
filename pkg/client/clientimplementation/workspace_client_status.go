package clientimplementation

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

func (s *workspaceClient) Status(
	ctx context.Context,
	opt client.StatusOptions,
) (client.Status, error) {
	s.m.Lock()
	defer s.m.Unlock()

	var (
		result client.Status
		err    error
	)
	switch {
	case s.isMachineProvider() && len(s.providerConfig.Exec.Status) > 0:
		result, err = s.machineStatus(ctx, opt)
	case opt.ContainerStatus:
		result, err = s.getContainerStatus(ctx)
	default:
		result, err = s.workspaceFolderStatus()
	}
	if err != nil || result != client.StatusNotFound {
		return result, err
	}

	if override, ok := s.taskStatusOverride(); ok {
		return override, nil
	}
	return result, nil
}

// taskStatusOverride reports Provisioning or Failed based on the most
// recently started `up` task for this workspace.
func (s *workspaceClient) taskStatusOverride() (client.Status, bool) {
	latest := s.latestUpTask()
	if latest == nil {
		return "", false
	}

	switch {
	case !latest.Status.Terminal():
		return client.StatusProvisioning, true
	case latest.Status == task.StatusFailed && !latest.Canceled():
		return client.StatusFailed, true
	default:
		return "", false
	}
}

// latestUpTask returns the most recently started `up` task recorded for this
// workspace, or nil if none exists or task state can't be read.
func (s *workspaceClient) latestUpTask() *task.State {
	store, err := task.NewStore()
	if err != nil {
		return nil
	}
	states, err := store.List()
	if err != nil {
		return nil
	}

	latest := newestUpTask(states, s.providerWorkspace.ID)
	if latest == nil {
		return nil
	}
	return store.ReconcileState(latest)
}

// newestUpTask picks the most recently started `up` task for workspaceID.
func newestUpTask(states []*task.State, workspaceID string) *task.State {
	var latest *task.State
	for _, st := range states {
		if st.WorkspaceID != workspaceID || st.Command != "up" {
			continue
		}
		if latest == nil || st.StartedAt.After(latest.StartedAt) {
			latest = st
		}
	}
	return latest
}

func (s *workspaceClient) isMachineRunning(ctx context.Context) (bool, error) {
	if !s.isMachineProvider() {
		return true, nil
	}

	machineClient, err := NewMachineClient(s.devsyConfig, s.providerConfig, s.providerMachine)
	if err != nil {
		return false, err
	}

	status, err := machineClient.Status(ctx, client.StatusOptions{})
	if err != nil {
		return false, fmt.Errorf("retrieve machine status: %w", err)
	}

	return status == client.StatusRunning, nil
}

func (s *workspaceClient) machineStatus(
	ctx context.Context,
	opt client.StatusOptions,
) (client.Status, error) {
	if s.providerMachine == nil {
		return client.StatusNotFound, nil
	}

	machineClient, err := NewMachineClient(s.devsyConfig, s.providerConfig, s.providerMachine)
	if err != nil {
		return client.StatusNotFound, err
	}

	status, err := machineClient.Status(ctx, opt)
	if err != nil {
		return status, err
	}

	if status == client.StatusRunning && opt.ContainerStatus {
		return s.getContainerStatus(ctx)
	}

	return status, nil
}

func (s *workspaceClient) workspaceFolderStatus() (client.Status, error) {
	workspaceFolder, err := provider.GetWorkspaceDir(
		s.providerWorkspace.Context,
		s.providerWorkspace.ID,
	)
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(workspaceFolder); err == nil {
		return client.StatusRunning, nil
	}

	return client.StatusNotFound, nil
}

func (s *workspaceClient) getContainerStatus(ctx context.Context) (client.Status, error) {
	stdout := &bytes.Buffer{}
	buf := &bytes.Buffer{}

	command, err := s.agentWorkspaceCommand("status")
	if err != nil {
		return "", err
	}

	if err := s.runProviderCommand(ctx, command, io.MultiWriter(stdout, buf), buf); err != nil {
		if reported := reportedError(buf.String()); reported != nil {
			return client.StatusNotFound, reported
		}
		return client.StatusNotFound, fmt.Errorf(
			"retrieve container status: %s: %w",
			buf.String(),
			err,
		)
	}

	parsed, err := client.ParseStatus(stdout.String())
	if err != nil {
		return client.StatusNotFound, fmt.Errorf(
			"parse container status: %s: %w",
			buf.String(),
			err,
		)
	}

	log.Debugf(
		"container status: stdout=%s, stderr=%s, parsed=%v",
		stdout.String(),
		buf.String(),
		parsed,
	)
	return parsed, nil
}
