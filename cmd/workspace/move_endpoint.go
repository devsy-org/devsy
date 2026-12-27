package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	devagent "github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/options"
	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	workspacepkg "github.com/devsy-org/devsy/pkg/workspace"
)

const dockerHostOption = "DOCKER_HOST"

type moveEndpoint struct {
	job     *moveJob
	side    moveSide
	config  *provider.ProviderConfig
	agent   provider.ProviderAgentConfig
	machine *provider.Machine
	client  client.WorkspaceClient
	host    workspacemove.Host
	content string
	created string
}

func (job *moveJob) lock(ctx context.Context) (func(), error) {
	end, err := job.endpoint(job.current())
	if err != nil {
		return nil, err
	}
	if err := end.client.Lock(ctx); err != nil {
		return nil, err
	}
	return end.client.Unlock, nil
}

func (job *moveJob) providerConfig(name string) (*provider.ProviderConfig, error) {
	added := job.config.Current().Providers[name]
	if added == nil {
		return nil, fmt.Errorf("provider %s is not set up; add it with `devsy provider add`", name)
	}
	if !added.Initialized {
		return nil, fmt.Errorf(
			"provider %s was added but never set up; run `devsy provider use %s` once, "+
				"or `devsy provider init %s`",
			name, name, name,
		)
	}
	loaded, err := provider.LoadProviderConfig(job.workspace.Context, name)
	if err != nil {
		return nil, fmt.Errorf("load provider %s: %w", name, err)
	}
	if loaded.IsProxyProvider() || loaded.IsDaemonProvider() || len(loaded.Exec.Command) == 0 {
		return nil, fmt.Errorf("provider %s cannot take part in a move", name)
	}
	return loaded, nil
}

func (job *moveJob) endpoint(side moveSide) (*moveEndpoint, error) {
	providerConfig, err := job.providerConfig(side.Provider.Name)
	if err != nil {
		return nil, err
	}
	end := &moveEndpoint{job: job, side: side, config: providerConfig}
	if side.Machine.ID != "" {
		end.machine, err = provider.LoadMachineConfig(job.workspace.Context, side.Machine.ID)
		if err != nil {
			return nil, fmt.Errorf("load machine %s: %w", side.Machine.ID, err)
		}
	}
	ws := provider.CloneWorkspace(job.workspace)
	ws.Provider, ws.Machine = side.Provider, side.Machine
	end.client, err = clientimplementation.NewWorkspaceClient(
		job.config,
		providerConfig,
		ws,
		end.machine,
	)
	if err != nil {
		return nil, err
	}
	end.agent = options.ResolveAgentConfig(job.config, providerConfig, ws, end.machine)
	if !end.agent.IsDockerDriver() {
		return nil, fmt.Errorf(
			"provider %s does not run workspaces with Docker",
			side.Provider.Name,
		)
	}
	end.host, err = end.newHost()
	return end, err
}

func (end *moveEndpoint) local() bool {
	return !end.config.IsMachineProvider() && end.agent.Local == config.BoolTrue
}

func (end *moveEndpoint) newHost() (workspacemove.Host, error) {
	name := end.side.Provider.Name
	if end.side.Machine.ID != "" {
		name += " (" + end.side.Machine.ID + ")"
	}
	if !end.local() {
		return workspacemove.Host{Name: name, Remote: true, Exec: end.exec, Dial: end.dial}, nil
	}
	if _, ok := end.config.Options[dockerHostOption]; !ok {
		return workspacemove.Host{}, fmt.Errorf(
			"provider %s has no %s option, so a move cannot tell which Docker it uses",
			name, dockerHostOption,
		)
	}
	values := end.side.Provider.Options
	if values == nil {
		values = end.job.config.Current().ProviderOptions(end.side.Provider.Name)
	}
	return workspacemove.Host{
		Name:       name,
		DockerHost: values[dockerHostOption].Value,
		Docker:     []string{end.dockerPath()},
		Env:        end.dockerEnv(),
	}, nil
}

func (end *moveEndpoint) exec(
	ctx context.Context,
	command string,
	pipes workspacemove.Pipes,
) error {
	return end.client.Command(ctx, client.CommandOptions{
		Command:   command,
		Stdin:     pipes.Stdin,
		Stdout:    pipes.Stdout,
		Stderr:    pipes.Stderr,
		RawStdout: true,
	})
}

func (end *moveEndpoint) dial(ctx context.Context, command string) (net.Conn, error) {
	return end.client.OpenCommandTransport(ctx, client.CommandTransportOptions{
		Command: command,
		Stderr:  io.Discard,
	})
}

func (end *moveEndpoint) start(ctx context.Context) error {
	if end.machine == nil {
		return nil
	}
	machine, err := clientimplementation.NewMachineClient(end.job.config, end.config, end.machine)
	if err != nil {
		return err
	}
	status, err := machine.Status(ctx, client.StatusOptions{})
	if err != nil {
		return err
	}
	switch status {
	case client.StatusRunning:
		return nil
	case client.StatusStopped:
		return machine.Start(ctx)
	}
	return fmt.Errorf("machine %s is %s", end.machine.ID, status)
}

func (end *moveEndpoint) connect(ctx context.Context) error {
	if err := end.start(ctx); err != nil {
		return err
	}
	if end.host.Remote {
		if err := end.findDocker(ctx); err != nil {
			return err
		}
	}
	content, err := end.contentFolder(ctx)
	end.content = content
	return err
}

func (end *moveEndpoint) dockerPath() string {
	if end.agent.Docker.Path != "" {
		return end.agent.Docker.Path
	}
	return "docker"
}

func (end *moveEndpoint) dockerEnv() []string {
	var environment []string
	for key, value := range end.agent.Docker.Env {
		if value != "" && !strings.Contains(value, "${") {
			environment = append(environment, key+"="+value)
		}
	}
	slices.Sort(environment)
	return environment
}

func (end *moveEndpoint) dockerCandidates() [][]string {
	environment := end.dockerEnv()
	docker := []string{end.dockerPath()}
	if len(environment) > 0 {
		docker = append(append([]string{"env"}, environment...), docker...)
	}
	return [][]string{docker, append([]string{"sudo", "-n"}, docker...)}
}

func (end *moveEndpoint) tryDocker(ctx context.Context) error {
	var failures []error
	for _, candidate := range end.dockerCandidates() {
		end.host.Docker = candidate
		_, err := end.host.Run(ctx, "version", "--format", "{{.Server.Version}}")
		if err == nil {
			return nil
		}
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func (end *moveEndpoint) findDocker(ctx context.Context) error {
	err := end.tryDocker(ctx)
	if err == nil {
		return nil
	}
	found, shellErr := end.host.Shell(ctx,
		"command -v "+shellescape.Quote(end.dockerPath())+" || true")
	if shellErr != nil {
		return fmt.Errorf("reach %s: %w", end.host.Name, shellErr)
	}
	if found != "" {
		return end.silentDocker("Docker on %s does not answer", err)
	}
	if end.dockerPath() != "docker" || end.agent.Docker.Install == "false" {
		return fmt.Errorf(
			"%s has no Docker and provider %s does not install it; "+
				"install Docker there and move again",
			end.host.Name, end.side.Provider.Name,
		)
	}
	if installErr := end.installDocker(ctx); installErr != nil {
		return fmt.Errorf("install Docker on %s, so nothing was moved: %w",
			end.host.Name, installErr)
	}
	if err := end.tryDocker(ctx); err != nil {
		return end.silentDocker("Docker was installed on %s but does not answer", err)
	}
	return nil
}

func (end *moveEndpoint) silentDocker(problem string, cause error) error {
	log.Warnf("%s: %v", end.host.Name, cause)
	return fmt.Errorf(problem+", so nothing was moved; start it there and move again",
		end.host.Name)
}

func (end *moveEndpoint) installDocker(ctx context.Context) error {
	log.Infof("installing Docker on %s", end.host.Name)
	output := log.Writer(log.LevelInfo)
	defer func() { _ = output.Close() }()
	err := devagent.InjectAgent(ctx, &devagent.InjectOptions{
		Exec: func(
			ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer,
		) error {
			return end.exec(ctx, command,
				workspacemove.Pipes{Stdin: stdin, Stdout: stdout, Stderr: stderr})
		},
		RemoteAgentPath: end.client.AgentPath(),
		DownloadURL:     end.client.AgentURL(),
		Command:         "true",
		Stdout:          output,
		Stderr:          output,
	})
	if err != nil {
		return err
	}
	return end.exec(ctx,
		shellescape.Quote(end.client.AgentPath())+" internal agent install-docker",
		workspacemove.Pipes{Stdout: output, Stderr: output})
}

func (end *moveEndpoint) contentFolder(ctx context.Context) (string, error) {
	ws := end.job.workspace
	if !end.host.Remote {
		if ws.Source.LocalFolder != "" {
			return ws.Source.LocalFolder, nil
		}
		return provider.GetWorkspaceContentDir(ws.Context, ws.ID)
	}
	if data := end.agent.DataPath; data != "" {
		return path.Join(data, "contexts", ws.Context, "workspaces", ws.ID, "content"), nil
	}
	home, err := end.host.Shell(ctx, `printf %s "${DEVSY_HOME:-$HOME/.devsy}"`)
	if err != nil {
		return "", err
	}
	if !path.IsAbs(home) {
		return "", fmt.Errorf("%s did not say where its home folder is", end.host.Name)
	}
	return path.Join(home, "contexts", ws.Context, "contents", ws.ID), nil
}

func (job *moveJob) destination(ctx context.Context) (*moveEndpoint, error) {
	side, created, err := job.targetSide(ctx)
	if err != nil {
		return nil, err
	}
	end, err := job.endpoint(side)
	if err != nil {
		return nil, errors.Join(err, job.deleteCreated(ctx, created))
	}
	end.created = created
	return end, nil
}

func (job *moveJob) targetSide(ctx context.Context) (moveSide, string, error) {
	name, machine, err := job.requestedTarget()
	if err != nil {
		return moveSide{}, "", err
	}
	providerConfig, err := job.providerConfig(name)
	if err != nil {
		return moveSide{}, "", err
	}
	side := moveSide{Provider: provider.WorkspaceProviderConfig{
		Name:    name,
		Options: job.config.Current().ProviderOptions(name),
	}}
	side.Machine.ID = machine
	if machine == "" && providerConfig.IsMachineProvider() {
		return job.provision(ctx, side)
	}
	return side, "", job.refuseSamePlace(side)
}

func (job *moveJob) refuseSamePlace(side moveSide) error {
	ws, machine := job.workspace, side.Machine.ID
	switch {
	case machine == "" && side.Provider.Name == ws.Provider.Name:
		return fmt.Errorf("%s is already on provider %s", ws.ID, side.Provider.Name)
	case machine != "" && machine == ws.Machine.ID:
		return fmt.Errorf("%s is already on machine %s", ws.ID, machine)
	}
	return nil
}

func (job *moveJob) requestedTarget() (name, machine string, err error) {
	name, machine = job.cmd.To, job.cmd.Machine
	if machine == "" {
		return name, "", nil
	}
	loaded, err := provider.LoadMachineConfig(job.workspace.Context, machine)
	if err != nil {
		return "", "", fmt.Errorf("load machine %s: %w", machine, err)
	}
	if name != "" && name != loaded.Provider.Name {
		return "", "", fmt.Errorf("machine %s belongs to provider %s, not %s",
			machine, loaded.Provider.Name, name)
	}
	return loaded.Provider.Name, machine, nil
}

func (job *moveJob) provision(ctx context.Context, side moveSide) (moveSide, string, error) {
	name := side.Provider.Name
	found, err := workspacepkg.FindProvider(job.config, name)
	if err != nil {
		return side, "", err
	}
	provisioned, err := workspacepkg.ProvisionMachine(ctx, job.config, found, job.workspace)
	if err != nil {
		return side, "", fmt.Errorf("create a machine with %s: %w", name, err)
	}
	side.Machine = provider.WorkspaceMachineConfig{
		ID:         provisioned.Machine.ID,
		AutoDelete: provisioned.AutoDelete,
	}
	if !provisioned.Created {
		return side, "", nil
	}
	return side, provisioned.Machine.ID, nil
}

func (job *moveJob) deleteCreated(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	log.Infof("deleting machine %s, which this move created", id)
	if err := job.deleteMachine(context.WithoutCancel(ctx), id); err != nil {
		return fmt.Errorf("delete machine %s with `devsy machine delete %s`: %w", id, id, err)
	}
	return nil
}

func (job *moveJob) deleteMachine(ctx context.Context, id string) error {
	machine, err := provider.LoadMachineConfig(job.workspace.Context, id)
	if err != nil {
		return err
	}
	providerConfig, err := job.providerConfig(machine.Provider.Name)
	if err != nil {
		return err
	}
	machineClient, err := clientimplementation.NewMachineClient(job.config, providerConfig, machine)
	if err != nil {
		return err
	}
	if err := machineClient.Delete(ctx, client.DeleteOptions{}); err != nil {
		return err
	}
	return clientimplementation.DeleteMachineFolder(job.workspace.Context, id)
}
