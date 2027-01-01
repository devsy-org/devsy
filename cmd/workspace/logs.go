package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/tunnel"
	clientpkg "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/ssh"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// LogsCmd holds the configuration.
type LogsCmd struct {
	*flags.GlobalFlags

	setupLogsFlags
}

// NewLogsCmd creates a new destroy command.
func NewLogsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &LogsCmd{
		GlobalFlags: globalFlags,
	}
	startCmd := &cobra.Command{
		Use:   "logs [flags] [workspace-path|workspace-name]",
		Short: "Print workspace logs",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}

	registerSetupLogsFlags(startCmd, &cmd.setupLogsFlags)

	return startCmd
}

// Run runs the command logic.
func (cmd *LogsCmd) Run(ctx context.Context, args []string) error {
	// Selectors are checked before any config, provider or storage access.
	if err := cmd.validateSource(args); err != nil {
		return err
	}
	if cmd.Source == sourceSetup {
		return cmd.runSetup(ctx, args)
	}

	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	client, err := cmd.getWorkspaceClient(ctx, devsyConfig, args)
	if err != nil {
		return err
	}

	sshServerCmd := shellescape.Quote(client.AgentPath()) + " internal ssh-server --stdio"
	sshServerCmd += log.ForwardFlagString()

	timeout := config.ParseTimeOption(devsyConfig, config.ContextOptionAgentInjectTimeout)
	containerID, err := logsContainerID(client)
	if err != nil {
		return err
	}

	pb, err := tunnel.NewPipeBridge()
	if err != nil {
		return err
	}
	defer pb.Close()

	return pb.RunPair(ctx,
		func(ctx context.Context, stdin, stdout *os.File) error {
			return injectLogsAgent(ctx, injectLogsAgentParams{
				client:       client,
				sshServerCmd: sshServerCmd,
				timeout:      timeout,
				stdin:        stdin,
				stdout:       stdout,
			})
		},
		func(ctx context.Context, stdout, stdin *os.File) error {
			return runLogsSession(stdout, stdin, client, containerID)
		},
	)
}

// getWorkspaceClient resolves args to a WorkspaceClient, rejecting proxy providers
// which don't support log streaming.
func (cmd *LogsCmd) getWorkspaceClient(
	ctx context.Context, devsyConfig *config.Config, args []string,
) (clientpkg.WorkspaceClient, error) {
	baseClient, err := workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: devsyConfig,
		Args:        args,
		Owner:       cmd.Owner,
	})
	if err != nil {
		return nil, fmt.Errorf("get workspace for logs: %w", err)
	}

	client, ok := baseClient.(clientpkg.WorkspaceClient)
	if !ok {
		return nil, fmt.Errorf("this command is not supported for proxy providers")
	}

	return client, nil
}

// injectLogsAgent injects the devsy agent binary over stdin/stdout and runs the
// remote ssh-server that runLogsSession then connects to.
func injectLogsAgent(ctx context.Context, params injectLogsAgentParams) error {
	info, err := localLogsAgentInfo(params.client)
	if err != nil {
		return err
	}
	var environment []string
	if info != nil {
		environment = provider.ToEnvironment(info.Workspace, info.Machine, info.Options, nil)
	}

	streamer := log.NewJSONLogStreamer(log.StreamerOptions{
		FallbackLevel:       log.LevelDebug,
		DetectLevelPrefixes: true,
	})
	defer func() { _ = streamer.Close() }()

	return agent.InjectAgent(ctx, &agent.InjectOptions{
		Exec: func(ctx context.Context, command string, stdinR io.Reader, stdoutW io.Writer, stderrW io.Writer) error {
			return params.client.Command(ctx, clientpkg.CommandOptions{
				Command:   command,
				Stdin:     stdinR,
				Stdout:    stdoutW,
				Stderr:    stderrW,
				RawStdout: true,
			})
		},
		LocalEnvironment: environment,
		IsLocal:          params.client.AgentLocal(),
		RemoteAgentPath:  params.client.AgentPath(),
		DownloadURL:      params.client.AgentURL(),
		Command:          params.sshServerCmd,
		Stdin:            params.stdin,
		Stdout:           params.stdout,
		Stderr:           streamer,
		Timeout:          params.timeout,
	})
}

func localLogsAgentInfo(
	workspaceClient clientpkg.WorkspaceClient,
) (*provider.AgentWorkspaceInfo, error) {
	if !workspaceClient.AgentLocal() {
		return nil, nil
	}
	_, info, err := workspaceClient.AgentInfo(provider.CLIOptions{})
	if err != nil {
		return nil, fmt.Errorf("get agent info for logs: %w", err)
	}
	if info.Agent.Driver != provider.ExternalDriver {
		return nil, nil
	}
	return info, nil
}

func logsContainerID(client clientpkg.WorkspaceClient) (string, error) {
	_, info, err := client.AgentInfo(provider.CLIOptions{ContainerTunnel: true})
	if err == nil {
		return info.LifecycleContainerID, nil
	}
	if _, recorded, recordedErr := client.AgentInfo(provider.CLIOptions{}); recordedErr == nil &&
		recorded.LifecycleContainerID != "" {
		return recorded.LifecycleContainerID, nil
	}
	return "", fmt.Errorf("resolve workspace container for logs: %w", err)
}

type injectLogsAgentParams struct {
	client       clientpkg.WorkspaceClient
	sshServerCmd string
	timeout      time.Duration
	stdin        *os.File
	stdout       *os.File
}

func runLogsSession(
	stdout, stdin *os.File,
	client clientpkg.WorkspaceClient,
	containerID string,
) error {
	info, err := localLogsAgentInfo(client)
	if err != nil {
		return err
	}
	sshClient, err := ssh.StdioClientWithUser(stdout, stdin, "")
	if err != nil {
		return err
	}
	defer func() { _ = sshClient.Close() }()

	session, err := sshClient.NewSession()
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	if info != nil {
		for name, value := range provider.ToOptions(info.Workspace, info.Machine, info.Options) {
			if err := session.Setenv(name, value); err != nil {
				return fmt.Errorf("set provider environment %q: %w", name, err)
			}
		}
	}

	session.Stdout = os.Stdout
	session.Stderr = os.Stderr
	return session.Run(logsAgentCommand(client, containerID) + log.ForwardFlagString())
}

func logsAgentCommand(client clientpkg.WorkspaceClient, containerID string) string {
	command := fmt.Sprintf(
		"%s internal agent workspace logs --context %s --id %s",
		shellescape.Quote(client.AgentPath()),
		shellescape.Quote(client.Context()),
		shellescape.Quote(client.Workspace()),
	)
	if containerID != "" {
		command += " --" + names.ContainerID + " " + shellescape.Quote(containerID)
	}
	return command
}
