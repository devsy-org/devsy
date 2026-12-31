package up

import (
	"context"
	"fmt"
	"io"
	"os"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/devcontainer/sshtunnel"
	"github.com/devsy-org/devsy/internal/ide/opener"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

func (cmd *UpCmd) devsyUp(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*config2.Result, error) {
	if err := client.Lock(ctx); err != nil {
		return nil, fmt.Errorf("lock workspace: %w", err)
	}
	defer client.Unlock()
	if err := checkWorkspaceBeforeUp(client.WorkspaceConfig()); err != nil {
		return nil, err
	}
	if cmd.Recreate {
		opener.KillBrowserTunnel(client.Context(), client.Workspace())
	}
	if cmd.ExpiresAfter == 0 {
		defer workspace2.RemovePassedExpiry(context.WithoutCancel(ctx), client)
	}

	result, err := cmd.dispatchLimited(ctx, devsyConfig, client)
	if err != nil {
		// Preserve a structured error envelope the agent may have forwarded
		// over the tunnel before exiting non-zero (e.g. host requirements
		// not met), so the caller can surface the real cause.
		if result.Err() != nil {
			return result, err
		}
		return nil, err
	}

	err = provider2.SaveWorkspaceResult(client.WorkspaceConfig(), result)
	if err != nil {
		return nil, saveResultError(result, err)
	}

	return result, nil
}

func checkWorkspaceBeforeUp(workspace *provider2.Workspace) error {
	current, err := provider2.LoadWorkspaceConfig(workspace.Context, workspace.ID)
	if err != nil {
		return fmt.Errorf("load workspace %s before starting it: %w", workspace.ID, err)
	}
	if current.UID != workspace.UID {
		return fmt.Errorf("workspace %s was replaced before it could start", workspace.ID)
	}
	return nil
}

// saveResultError names the agent failure when one preceded the save error.
// The agent cleans up the workspace directory when it fails, and the save then
// reports a missing workspace that hides the real cause.
func saveResultError(result *config2.Result, err error) error {
	if result != nil && result.AgentExit != "" {
		return fmt.Errorf("%s; save workspace result: %w", result.AgentExit, err)
	}
	return fmt.Errorf("save workspace result: %w", err)
}

func (cmd *UpCmd) validateInteractiveRoute(client client2.BaseWorkspaceClient) error {
	if !cmd.InteractivePostStart {
		return nil
	}
	switch client.(type) {
	case client2.WorkspaceClient:
		return nil
	case client2.ProxyClient:
		return fmt.Errorf("--interactive-post-start is unsupported with proxy workspaces")
	}
	return nil
}

func (cmd *UpCmd) dispatchClient(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*config2.Result, error) {
	if err := cmd.validateInteractiveRoute(client); err != nil {
		return nil, err
	}
	switch client := client.(type) {
	case client2.WorkspaceClient:
		return cmd.devsyUpMachine(ctx, devsyConfig, client)
	case client2.ProxyClient:
		return cmd.devsyUpProxy(ctx, client)
	default:
		return nil, fmt.Errorf("unsupported client type: %T", client)
	}
}

func (cmd *UpCmd) devsyUpProxy(
	ctx context.Context,
	client client2.ProxyClient,
) (*config2.Result, error) {
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = stdoutWriter.Close() }()
	defer func() { _ = stdinWriter.Close() }()

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errChan := make(chan error, 1)
	go func() {
		defer log.Debug("done executing up command")
		defer cancel()
		errChan <- cmd.runProxyUpCommand(ctx, client, stdinReader, stdoutWriter)
	}()

	result, err := tunnelserver.RunUpServer(cancelCtx, tunnelserver.UpSpec{
		Reader:                 stdoutReader,
		Writer:                 stdinWriter,
		AllowGitCredentials:    true,
		AllowDockerCredentials: true,
		Workspace:              client.WorkspaceConfig(),
		Options: append([]tunnelserver.Option{
			tunnelserver.WithGitToken(cmd.GitToken),
			tunnelserver.WithStatusReporter(cmd.reporter()),
		}, cmd.setupHop.Options()...),
	})
	if err != nil {
		return nil, fmt.Errorf("run tunnel machine: %w", err)
	}

	return result, <-errChan
}

func (cmd *UpCmd) runProxyUpCommand(
	ctx context.Context,
	client client2.ProxyClient,
	stdin *os.File,
	stdout *os.File,
) error {
	baseOptions := cmd.buildWorkspaceOptions(client.WorkspaceConfig())
	baseOptions.HostTrust = ""

	err := client.Up(ctx, client2.UpOptions{
		CLIOptions: baseOptions,
		Debug:      log.DebugEnabled(),
		Stdin:      stdin,
		Stdout:     stdout,
	})
	if err != nil {
		return fmt.Errorf("executing up proxy command: %w", err)
	}

	return nil
}

func (cmd *UpCmd) buildWorkspaceOptions(workspace *provider2.Workspace) provider2.CLIOptions {
	baseOptions := cmd.CLIOptions
	baseOptions.ID = workspace.ID
	if workspace.DevContainerConfig == nil {
		baseOptions.DevContainerPath = workspace.DevContainerPath
		baseOptions.DevContainerID = workspace.DevContainerID
	}
	baseOptions.DevContainerImage = workspace.DevContainerImage
	baseOptions.DevContainerSource = workspace.DevContainerSource
	baseOptions.IDE = workspace.IDE.Name
	baseOptions.IDEOptions = nil
	baseOptions.Source = workspace.Source.String()
	for optionName, optionValue := range workspace.IDE.Options {
		baseOptions.IDEOptions = append(
			baseOptions.IDEOptions,
			optionName+"="+optionValue.Value,
		)
	}

	return baseOptions
}

func (cmd *UpCmd) devsyUpMachine(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.WorkspaceClient,
) (*config2.Result, error) {
	err := clientimplementation.StartWait(ctx, client, true)
	if err != nil {
		return nil, fmt.Errorf("wait for machine: %w", err)
	}

	log.Debug("creating devcontainer")
	defer log.Debug("done creating devcontainer")

	return cmd.devsyUpMachineSSH(ctx, devsyConfig, client)
}

func (cmd *UpCmd) devsyUpMachineSSH(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.WorkspaceClient,
) (*config2.Result, error) {
	owner, lifecycleOption := cmd.newLifecycleTerminalOwner()
	if owner != nil {
		defer owner.Close()
	}
	cliOptions := withoutSecretValues(cmd.CLIOptions)
	cliOptions.HostTrust = cmd.requestedHostTrust()
	workspaceInfo, wInfo, err := client.AgentInfo(cliOptions)
	if err != nil {
		return nil, fmt.Errorf("get agent info: %w", err)
	}
	if err := agent.ValidateRestartLabels(wInfo); err != nil {
		return nil, err
	}

	sshTunnelCmd := shellescape.Quote(client.AgentPath()) + " internal ssh-server --stdio"
	sshTunnelCmd += log.ForwardFlagString()

	agentCommand := workspaceAgentCommand(
		client.AgentPath(),
		workspaceInfo,
		cmd.LifecycleTerminal != nil,
	)

	options := append([]tunnelserver.Option{
		tunnelserver.WithSecrets(cmd.SecretsEnv, cmd.SecretsMount),
		tunnelserver.WithGitToken(cmd.GitToken),
		tunnelserver.WithStatusReporter(cmd.reporter()),
	}, cmd.setupHop.Options()...)
	if lifecycleOption != nil {
		options = append(options, lifecycleOption)
	}
	var environment map[string]string
	if wInfo.Agent.Driver == provider2.ExternalDriver && wInfo.Agent.Local == config.BoolTrue {
		environment = provider2.ToOptions(wInfo.Workspace, wInfo.Machine, wInfo.Options)
	}
	return sshtunnel.ExecuteCommand(ctx, sshtunnel.ExecuteCommandOptions{
		Client: client,
		AddPrivateKeys: devsyConfig.ContextOption(
			config.ContextOptionSSHAddPrivateKeys,
		) == config.BoolTrue,
		DisableAgentForwarding: devsyConfig.ContextOption(
			config.ContextOptionSSHAgentForwarding,
		) == config.BoolFalse,
		AgentInject: newAgentInjectFunc(client, wInfo),
		SSHCommand:  sshTunnelCmd,
		Command:     agentCommand,
		EnvVars:     environment,
		TunnelServerFunc: func(ctx context.Context, stdin io.WriteCloser, stdout io.Reader) (*config2.Result, error) {
			return tunnelserver.RunUpServer(ctx, tunnelserver.UpSpec{
				Reader:                 stdout,
				Writer:                 stdin,
				AllowGitCredentials:    client.AgentInjectGitCredentials(cmd.CLIOptions),
				AllowDockerCredentials: client.AgentInjectDockerCredentials(cmd.CLIOptions),
				Workspace:              client.WorkspaceConfig(),
				Options:                options,
			})
		},
	})
}

func (cmd *UpCmd) newLifecycleTerminalOwner() (*interactivePostStart, tunnelserver.Option) {
	request := cmd.LifecycleTerminal
	if request == nil {
		return nil, nil
	}
	gate := terminalStatusGate(cmd.reporter())
	owner := newInteractivePostStart(interactivePostStartOptions{
		stdin: os.Stdin, stdout: os.Stdout, rows: cmd.TerminalRows,
		columns: cmd.TerminalColumns, term: os.Getenv("TERM"),
		status: gate, output: cmd.stdout(),
	})
	return owner, tunnelserver.WithLifecycleTerminalOwner(owner, *request)
}

func workspaceAgentCommand(agentPath, workspaceInfo string, lifecycleTerminal bool) string {
	command := fmt.Sprintf(
		"%s internal agent workspace up --workspace-info %s",
		shellescape.Quote(agentPath),
		shellescape.Quote(workspaceInfo),
	)
	command += log.ForwardFlagString()
	if lifecycleTerminal {
		command += " " + shellescape.Quote("--lifecycle-terminal-protocol=1")
	}
	return command
}

func withoutSecretValues(options provider2.CLIOptions) provider2.CLIOptions {
	options.SecretsEnv = nil
	options.SecretsMount = nil
	return options
}

func newAgentInjectFunc(
	client client2.WorkspaceClient,
	wInfo *provider2.AgentWorkspaceInfo,
) sshtunnel.AgentInjectFunc {
	var localEnvironment []string
	if wInfo.Agent.Driver == provider2.ExternalDriver && wInfo.Agent.Local == config.BoolTrue {
		localEnvironment = provider2.ToEnvironment(
			wInfo.Workspace,
			wInfo.Machine,
			wInfo.Options,
			nil,
		)
	}
	return func(
		cancelCtx context.Context,
		sshCmd string,
		sshTunnelStdinReader io.Reader, sshTunnelStdoutWriter io.Writer,
		writer io.WriteCloser,
	) error {
		return agent.InjectAgent(cancelCtx, &agent.InjectOptions{
			Exec: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
				return client.Command(ctx, client2.CommandOptions{
					Command:   command,
					Stdin:     stdin,
					Stdout:    stdout,
					Stderr:    stderr,
					RawStdout: true,
				})
			},
			LocalEnvironment: localEnvironment,
			IsLocal:          client.AgentLocal(),
			RemoteAgentPath:  client.AgentPath(),
			DownloadURL:      client.AgentURL(),
			Command:          sshCmd,
			Stdin:            sshTunnelStdinReader,
			Stdout:           sshTunnelStdoutWriter,
			Stderr:           writer,
			Timeout:          wInfo.InjectTimeout,
		})
	}
}
