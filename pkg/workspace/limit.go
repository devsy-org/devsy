package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/netlimit"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

var errNotLimitable = errors.New(
	"only workspaces in Docker, or in MicroSandbox on this computer, can be limited for now",
)

type Limitable struct {
	Docker     netlimit.Docker
	DockerPath string
	// Remote marks a workspace on another machine.
	Remote      bool
	Container   string
	Project     string
	Running     bool
	DownloadURL string
}

func FindLimitable(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) (Limitable, error) {
	var found Limitable
	full, ok := client.(client2.WorkspaceClient)
	if !ok {
		return found, errNotLimitable
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil {
		return found, err
	}
	if !info.Agent.IsDockerDriver() {
		return found, errNotLimitable
	}
	found.DockerPath = info.Agent.Docker.Path
	found.Remote = info.Agent.Local != config.BoolTrue
	found.Docker = DockerFor(client, &netlimit.State{
		Docker: found.DockerPath, Remote: found.Remote,
	})
	found.DownloadURL = info.Agent.DownloadURL
	details, err := findContainer(ctx, client, info, found)
	if err != nil {
		return found, fmt.Errorf("find the workspace container: %w", err)
	}
	if details != nil {
		found.Container = details.ID
		found.Project = details.Config.Labels[config.ComposeProjectLabel]
		found.Running = details.State.Status == devcconfig.ContainerStatusRunning
	}
	return found, nil
}

func findContainer(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	info *provider.AgentWorkspaceInfo,
	found Limitable,
) (*devcconfig.ContainerDetails, error) {
	label := config.DevcontainerIDLabel + "=" +
		devcontainer.GetRunnerIDFromWorkspace(client.WorkspaceConfig())
	if !found.Remote {
		runtime := NewDockerRuntime(client.WorkspaceConfig(), "")
		runtime.localAgentDataPath = &info.Agent.DataPath
		return runtime.helper.FindDevContainer(ctx, []string{label})
	}
	return findRemoteContainer(ctx, found.Docker, label)
}

func findRemoteContainer(
	ctx context.Context,
	docker netlimit.Docker,
	label string,
) (*devcconfig.ContainerDetails, error) {
	listed, err := docker.Run(ctx, nil, "ps", "-a", "-q", "--no-trunc", "--filter", "label="+label)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(listed))
	if len(ids) == 0 {
		return nil, nil //nolint:nilnil // the workspace has no container
	}
	raw, err := docker.Run(ctx, nil, "container", "inspect", ids[0])
	if err != nil {
		return nil, err
	}
	var details []*devcconfig.ContainerDetails
	if err := json.Unmarshal(raw, &details); err != nil || len(details) != 1 {
		return nil, fmt.Errorf("read the settings of container %s", ids[0])
	}
	return details[0], nil
}

// DockerFor returns the Docker that holds a workspace's limit.
func DockerFor(client client2.BaseWorkspaceClient, state *netlimit.State) netlimit.Docker {
	if !state.Remote {
		return netlimit.CLI{Path: state.Docker}
	}
	return netlimit.Remote{Path: state.Docker, Exec: func(
		ctx context.Context,
		command string,
		stdin io.Reader,
		stdout, stderr io.Writer,
	) error {
		full, ok := client.(client2.WorkspaceClient)
		if !ok {
			return errNotLimitable
		}
		return full.Command(ctx, client2.CommandOptions{
			Command: command, Stdin: stdin, Stdout: stdout, Stderr: stderr, RawStdout: true,
		})
	}}
}

func DetectComposeLimit(ctx context.Context, client client2.BaseWorkspaceClient) (string, error) {
	full, ok := client.(client2.WorkspaceClient)
	if !ok || full.WorkspaceConfig() == nil {
		return "", nil
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil || info == nil {
		return "", err
	}
	return devcontainer.DetectLocalComposeLimit(ctx, info)
}

func ComposeLimit(
	client client2.BaseWorkspaceClient,
	docker netlimit.Docker,
	project string,
) netlimit.Compose {
	return netlimit.Compose{
		Docker:  docker,
		Project: project,
		Record:  netlimit.Record{Context: client.Context(), Workspace: client.Workspace()},
	}
}

func LiftLimit(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	state *netlimit.State,
) error {
	if project := state.ComposeProject(); project != "" {
		compose := ComposeLimit(client, DockerFor(client, state), project)
		return compose.Lift(ctx, state)
	}
	found, err := FindLimitable(ctx, client)
	if err != nil {
		return err
	}
	if found.Container == "" {
		return netlimit.RemoveProxy(ctx, found.Docker, state)
	}
	if found.Running {
		return netlimit.Lift(ctx, found.Docker, state, found.Container)
	}
	return liftStoppedLimit(ctx, found, state)
}

func liftStoppedLimit(ctx context.Context, found Limitable, state *netlimit.State) error {
	if err := netlimit.CheckStart(ctx, found.Docker, found.Container); err != nil {
		return err
	}
	if _, err := found.Docker.Run(ctx, nil, "start", found.Container); err != nil {
		return fmt.Errorf("start the workspace: %w", err)
	}
	defer func() {
		_, _ = found.Docker.Run(context.WithoutCancel(ctx), nil, "stop", found.Container)
	}()
	return netlimit.Lift(ctx, found.Docker, state, found.Container)
}
