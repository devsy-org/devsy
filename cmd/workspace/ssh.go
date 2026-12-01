package workspace

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/machine"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/credentials"
	cliflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"github.com/devsy-org/devsy/pkg/transport"
	"github.com/devsy-org/devsy/pkg/tunnel"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
)

const (
	DisableSSHKeepAlive      time.Duration = 0 * time.Second
	sshKeepAliveProbeTimeout               = 10 * time.Second
	sshKeepAliveMaxFailures                = 3
)

// SSHCmd holds the ssh cmd flags.
type SSHCmd struct {
	*flags.GlobalFlags

	ForwardPortsTimeout string
	ForwardPorts        []string
	ReverseForwardPorts []string
	SendEnvVars         []string
	SetEnvVars          []string

	Stdio                     bool
	JumpContainer             bool
	ReuseSSHAuthSock          string
	AgentForwarding           bool
	GPGAgentForwarding        bool
	GitSSHSignatureForwarding bool
	GitSSHSigningKey          string

	// ssh keepalive options
	SSHKeepAliveInterval time.Duration `json:"sshKeepAliveInterval,omitempty"`

	StartServices   bool
	TermMode        string
	InstallTerminfo bool

	Command string
	User    string
	WorkDir string
}

// NewSSHCmd creates a new ssh command.
func NewSSHCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &SSHCmd{
		GlobalFlags: f,
	}
	sshCmd := &cobra.Command{
		Use:   "ssh [flags] [workspace-folder|workspace-name]",
		Short: "Open an SSH session to a workspace",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.execute(cobraCmd.Context(), args)
		},
		ValidArgsFunction: func(
			rootCmd *cobra.Command, args []string, toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			return completion.GetWorkspaceSuggestions(
				rootCmd,
				completion.SuggestionRequest{
					Context:    cmd.Context,
					Provider:   cmd.Provider,
					Args:       args,
					ToComplete: toComplete,
					Owner:      cmd.Owner,
				},
			)
		},
	}

	cmd.registerFlags(sshCmd)

	return sshCmd
}

// Run runs the command logic.
func (cmd *SSHCmd) Run(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	cmd.addPrivateKeysToAgentIfEnabled(ctx, devsyConfig)

	// get user
	if cmd.User == "" {
		var err error
		cmd.User, err = devssh.GetUser(
			client.WorkspaceConfig().ID,
			client.WorkspaceConfig().SSHConfigPath,
			client.WorkspaceConfig().SSHConfigIncludePath,
		)
		if err != nil {
			return err
		}
	}

	// set default context if needed
	if cmd.Context == "" {
		cmd.Context = devsyConfig.DefaultContext
	}

	workspaceClient, ok := client.(client2.WorkspaceClient)
	if ok {
		return cmd.jumpContainer(ctx, devsyConfig, workspaceClient)
	}
	proxyClient, ok := client.(client2.ProxyClient)
	if ok {
		return cmd.startProxyTunnel(ctx, devsyConfig, proxyClient)
	}
	daemonClient, ok := client.(client2.DaemonClient)
	if ok {
		return cmd.jumpContainerTailscale(ctx, devsyConfig, daemonClient)
	}

	return nil
}

func (cmd *SSHCmd) registerFlags(sshCmd *cobra.Command) {
	cmd.registerPortForwardingFlags(sshCmd)
	cmd.registerEnvFlags(sshCmd)
	cmd.registerSessionFlags(sshCmd)
	cmd.registerAgentForwardingFlags(sshCmd)
	cmd.registerServiceFlags(sshCmd)
	cmd.registerTerminalFlags(sshCmd)
}

func (cmd *SSHCmd) registerPortForwardingFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.StringArray(
			&cmd.ForwardPorts,
			names.ForwardPorts,
			nil,
			"Specifies that connections to the given TCP port or Unix socket on the local (client) "+
				"host are to be forwarded to the given host and port, or Unix socket, on the remote side.",
		).
			Shorthand("L"),
		cliflags.StringArray(
			&cmd.ReverseForwardPorts,
			names.ReverseForwardPorts,
			nil,
			"Specifies that connections to the given TCP port or Unix socket on the local (client) "+
				"host are to be reverse forwarded to the given host and port, or Unix socket, on the remote side.",
		).
			Shorthand("R"),
		cliflags.String(
			&cmd.ForwardPortsTimeout,
			names.ForwardPortsTimeout,
			"",
			"Specifies the timeout after which the command should terminate when the ports are unused.",
		),
	)
}

func (cmd *SSHCmd) registerEnvFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.StringArray(&cmd.SendEnvVars, names.SendEnv, nil,
			"Specifies which local env variables shall be sent to the container."),
		cliflags.StringArray(&cmd.SetEnvVars, names.SetEnv, nil,
			"Specifies env variables to be set in the container."),
	)
}

func (cmd *SSHCmd) registerSessionFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.String(
			&cmd.Command,
			names.Command,
			"",
			"The command to execute within the workspace",
		),
		cliflags.String(&cmd.User, names.User, "", "The user of the workspace to use"),
		cliflags.String(&cmd.WorkDir, names.Workdir, "", "The working directory in the container"),
		cliflags.Bool(
			&cmd.Stdio,
			names.Stdio,
			false,
			"If true will tunnel connection through stdout and stdin",
		),
	)
}

func (cmd *SSHCmd) registerAgentForwardingFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.Bool(&cmd.AgentForwarding, names.AgentForwarding, true,
			"If true forward the local ssh keys to the remote machine"),
		cliflags.String(&cmd.ReuseSSHAuthSock, names.ReuseSSHAuthSock, "",
			"If set, the SSH_AUTH_SOCK is expected to already be available in the workspace "+
				"(under /tmp using the key provided) and the connection reuses this instead of creating a new one").
			Hidden(),
		cliflags.Bool(&cmd.GPGAgentForwarding, names.SSHGPGForwarding, false,
			"Forward the local gpg-agent to the remote machine"),
		cliflags.String(&cmd.GitSSHSigningKey, names.GitSSHSigningKey, "",
			"The SSH signing key to use for git commit signing inside the workspace"),
	)
}

func (cmd *SSHCmd) registerServiceFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.Bool(&cmd.StartServices, names.StartServices, true,
			"If false will not start any port-forwarding or git / docker credentials helper"),
		cliflags.Duration(&cmd.SSHKeepAliveInterval, names.SSHKeepAliveInterval, 55*time.Second,
			"How often should keepalive request be made (55s)"),
	)
}

func (cmd *SSHCmd) registerTerminalFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.String(&cmd.TermMode, names.TermMode, machine.TermModeAuto,
			"PTY TERM selection mode: auto, strict, fallback"),
		cliflags.Bool(&cmd.InstallTerminfo, names.InstallTerminfo, false,
			"Install local TERM terminfo on remote before PTY"),
	)
}

func (cmd *SSHCmd) addPrivateKeysToAgentIfEnabled(ctx context.Context, devsyConfig *config.Config) {
	if devsyConfig.ContextOption(config.ContextOptionSSHAgentForwarding) != config.BoolTrue ||
		devsyConfig.ContextOption(config.ContextOptionSSHAddPrivateKeys) != config.BoolTrue {
		return
	}
	log.Debug(
		"adding ssh keys to agent, disable via 'devsy context set -o SSH_ADD_PRIVATE_KEYS=false'",
	)
	if err := devssh.AddPrivateKeysToAgent(ctx); err != nil {
		log.Debugf("error adding private keys to ssh-agent: %v", err)
	}
}

func (cmd *SSHCmd) execute(ctx context.Context, args []string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig:    devsyConfig,
		Args:           args,
		ChangeLastUsed: true,
		Owner:          cmd.Owner,
		LocalOnly:      cmd.Stdio,
	})
	if err != nil {
		return err
	}
	return cmd.Run(ctx, devsyConfig, client)
}

func (cmd *SSHCmd) jumpContainerTailscale(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.DaemonClient,
) error {
	log.Debugf("starting tailscale connection")

	err := client.CheckWorkspaceReachable(ctx)
	if err != nil {
		return err
	}

	toolSSHClient, sshClient, err := client.SSHClients(ctx, cmd.User)
	if err != nil {
		return err
	}
	defer func() { _ = toolSSHClient.Close() }()
	defer func() { _ = sshClient.Close() }()

	// Forward or reverse-forward ports if specified
	if handled, err := cmd.forwardPortsIfRequested(ctx, toolSSHClient); handled {
		return err
	}

	githubEnv := cmd.startServicesDaemon(ctx, devsyConfig, client, toolSSHClient)

	gpgTunnel := newGPGTunnel(cmd, devsyConfig)
	defer runGPGTunnelInBackground(ctx, gpgTunnel, toolSSHClient)()

	// Handle ssh stdio mode
	if cmd.Stdio {
		if cmd.SSHKeepAliveInterval != DisableSSHKeepAlive {
			go startSSHKeepAlive(ctx, toolSSHClient, cmd.SSHKeepAliveInterval)
		}

		return client.DirectTunnel(ctx, os.Stdin, os.Stdout)
	}

	// Connect to the inner server and handle user session
	return machine.RunSSHSession(
		ctx,
		sshClient,
		machine.RunSSHSessionOptions{
			AgentForwarding: cmd.AgentForwarding,
			Command:         cmd.Command,
			SessionOptions: machine.SSHSessionOptions{
				TermMode:        cmd.TermMode,
				InstallTerminfo: cmd.InstallTerminfo,
				EnvVars:         githubEnv,
			},
			Stderr: os.Stderr,
		},
	)
}

func (cmd *SSHCmd) startServicesDaemon(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.DaemonClient,
	sshClient *ssh.Client,
) map[string]string {
	if !cmd.StartServices {
		return tunnel.GitHubSessionEnvironment(credentials.Readiness{GitHubState: "disabled"})
	}
	status := clientimplementation.StartPreparedServicesDaemon(
		ctx,
		clientimplementation.StartServicesDaemonOptions{
			DevsyConfig:  devsyConfig,
			Client:       client,
			SSHClient:    sshClient,
			User:         cmd.User,
			ForwardPorts: false,
			ExtraPorts:   nil,
		},
	)
	return tunnel.GitHubSessionEnvironment(status)
}

func (cmd *SSHCmd) startProxyTunnel(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.ProxyClient,
) error {
	log.Debugf("start proxy tunnel")
	conn, err := client.OpenSSHTransport(ctx, client2.SSHTransportOptions{User: cmd.User})
	if err != nil {
		return err
	}
	return transport.RunManaged(transport.RunManagedOptions{
		Parent:        ctx,
		Conn:          conn,
		TransportSide: transport.SideProvider,
		Metadata: transport.LogMetadata{
			Provider: client.Provider(), Mode: "proxy",
			Workspace: client.Workspace(), TransportImpl: "callback",
		},
		Handler: func(ctx context.Context) error {
			containerClient, err := devssh.ClientFromManagedConn(
				ctx, conn, devssh.ManagedClientOptions{User: cmd.User},
			)
			if err != nil {
				return err
			}
			defer func() { _ = containerClient.Close() }()
			return cmd.startTunnel(ctx, devsyConfig, containerClient, client)
		},
	})
}

func (cmd *SSHCmd) retrieveEnVars() (map[string]string, error) {
	envVars := make(map[string]string)
	for _, envVar := range cmd.SendEnvVars {
		envVarValue, exist := os.LookupEnv(envVar)
		if exist {
			envVars[envVar] = envVarValue
		}
	}
	for _, envVar := range cmd.SetEnvVars {
		parts := strings.Split(envVar, "=")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid env var: %s", envVar)
		}
		envVars[parts[0]] = parts[1]
	}

	return envVars, nil
}

func (cmd *SSHCmd) jumpContainer(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.WorkspaceClient,
) error {
	// lock the workspace as long as we init the connection
	err := client.Lock(ctx)
	if err != nil {
		return err
	}
	defer client.Unlock()

	// start the workspace
	err = clientimplementation.StartWait(ctx, client, false)
	if err != nil {
		return err
	}

	envVars, err := cmd.retrieveEnVars()
	if err != nil {
		return err
	}

	// tunnel to container
	return tunnel.NewContainerTunnel(client).
		Run(ctx, func(ctx context.Context, containerClient *ssh.Client) error {
			// we have a connection to the container, make sure others can connect as well
			client.Unlock()

			// start ssh tunnel
			return cmd.startTunnel(ctx, devsyConfig, containerClient, client)
		}, devsyConfig, envVars)
}

func (cmd *SSHCmd) startTunnel(
	ctx context.Context,
	devsyConfig *config.Config,
	containerClient *ssh.Client,
	workspaceClient client2.BaseWorkspaceClient,
) error {
	if handled, err := cmd.forwardPortsIfRequested(ctx, containerClient); handled {
		return err
	}

	githubEnv := cmd.startTunnelServices(ctx, devsyConfig, containerClient, workspaceClient)

	writer, cleanup := cmd.setupTunnelWriter(ctx, devsyConfig, containerClient)
	defer cleanup()

	workdir := resolveWorkdir(cmd.WorkDir, workspaceClient)

	log.Debugf("run outer container tunnel")
	command := cmd.buildSSHServerCommand(workdir, resolveAgentConfig(workspaceClient))

	envVars, err := cmd.retrieveEnVars()
	if err != nil {
		return err
	}
	maps.Copy(envVars, githubEnv)

	// Traffic is coming in from the outside, we need to forward it to the container
	if cmd.Stdio {
		return devssh.Run(ctx, devssh.RunOptions{
			Client:  containerClient,
			Command: command,
			Stdin:   os.Stdin,
			Stdout:  os.Stdout,
			Stderr:  writer,
			EnvVars: envVars,
		})
	}

	return cmd.runInteractiveTunnelSession(ctx, runInteractiveTunnelSessionParams{
		devsyConfig:     devsyConfig,
		containerClient: containerClient,
		command:         command,
		envVars:         envVars,
		writer:          writer,
	})
}

// resolveAgentConfig returns the workspace's agent config when workspaceClient
// exposes it, or a zero value otherwise.
func resolveAgentConfig(workspaceClient client2.BaseWorkspaceClient) provider.ProviderAgentConfig {
	full, ok := workspaceClient.(client2.WorkspaceClient)
	if !ok {
		return provider.ProviderAgentConfig{}
	}
	_, agentInfo, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil {
		log.Debugf("resolve agent info: %v", err)
		return provider.ProviderAgentConfig{}
	}
	return agentInfo.Agent
}

// setupTunnelWriter wires up the JSON log pipe and GPG agent tunnel shared by
// both tunnel modes. buildSSHServerCommand runs `devsy internal ssh-server`,
// which always logs structured JSON on stderr; PipeJSONStream re-emits each
// line at its original level instead of double-wrapping it as another log
// entry. The returned cleanup func stops the GPG tunnel before closing and
// draining the writer, matching the original defer ordering.
func (cmd *SSHCmd) setupTunnelWriter(
	ctx context.Context,
	devsyConfig *config.Config,
	containerClient *ssh.Client,
) (io.Writer, func()) {
	writer, writerDone := log.PipeJSONStream()

	gpgTunnel := newGPGTunnel(cmd, devsyConfig)
	stopGPGTunnel := runGPGTunnelInBackground(ctx, gpgTunnel, containerClient)

	return writer, func() {
		stopGPGTunnel()
		_ = writer.Close()
		<-writerDone
	}
}

type runInteractiveTunnelSessionParams struct {
	devsyConfig     *config.Config
	containerClient *ssh.Client
	command         string
	envVars         map[string]string
	writer          io.Writer
}

func (cmd *SSHCmd) runInteractiveTunnelSession(
	ctx context.Context,
	params runInteractiveTunnelSessionParams,
) error {
	return machine.StartSSHSession(ctx, machine.StartSSHSessionOptions{
		User:    cmd.User,
		Command: cmd.Command,
		AgentForwarding: cmd.AgentForwarding &&
			params.devsyConfig.ContextOption(
				config.ContextOptionSSHAgentForwarding,
			) == config.BoolTrue,
		SessionOptions: machine.SSHSessionOptions{
			TermMode:        cmd.TermMode,
			InstallTerminfo: cmd.InstallTerminfo,
			EnvVars:         params.envVars,
		},
		Exec: func(ctx context.Context, stdin io.Reader, stdout io.Writer, _ io.Writer) error {
			if cmd.SSHKeepAliveInterval != DisableSSHKeepAlive {
				go startSSHKeepAlive(ctx, params.containerClient, cmd.SSHKeepAliveInterval)
			}
			return devssh.Run(ctx, devssh.RunOptions{
				Client:  params.containerClient,
				Command: params.command,
				Stdin:   stdin,
				Stdout:  stdout,
				Stderr:  params.writer,
				EnvVars: params.envVars,
			})
		},
		// Guest stderr is user data; only the outer helper emits JSON diagnostics.
		Stderr: os.Stderr,
	})
}

func (cmd *SSHCmd) startTunnelServices(
	ctx context.Context,
	devsyConfig *config.Config,
	containerClient *ssh.Client,
	workspaceClient client2.BaseWorkspaceClient,
) map[string]string {
	if !cmd.StartServices {
		return tunnel.GitHubSessionEnvironment(credentials.Readiness{GitHubState: "disabled"})
	}

	opts := startServicesOptions{
		ConfigureDockerCredentials: devsyConfig.ContextOption(
			config.ContextOptionSSHInjectDockerCredentials,
		) == config.BoolTrue,
		ConfigureGitHubCredentials: devsyConfig.ContextOption(
			config.ContextOptionGitHubCLIForwarding,
		) == config.BoolTrue,
		ConfigureGitCredentials: devsyConfig.ContextOption(
			config.ContextOptionSSHInjectGitCredentials,
		) == config.BoolTrue,
		ConfigureGitSSHSignatureHelper: devsyConfig.ContextOption(
			config.ContextOptionGitSSHSignatureForwarding,
		) == config.BoolTrue,
		GitSSHSigningKey: cmd.GitSSHSigningKey,
	}
	status := cmd.startServices(ctx, devsyConfig, serviceTarget{
		client:    containerClient,
		workspace: workspaceClient.WorkspaceConfig(),
	}, opts)
	return tunnel.GitHubSessionEnvironment(status)
}

func (cmd *SSHCmd) buildSSHServerCommand(
	workdir string,
	agent provider.ProviderAgentConfig,
) string {
	commandArgs := []string{
		agent.ContainerInstallPath(),
		"internal",
		"ssh-server",
		names.Flag(names.TrackActivity),
		names.Flag(names.Stdio),
		names.Flag(names.Workdir),
		workdir,
	}
	if cmd.ReuseSSHAuthSock != "" {
		log.Debug("reusing SSH_AUTH_SOCK")
		commandArgs = append(
			commandArgs,
			names.Flag(names.ReuseSSHAuthSock),
			cmd.ReuseSSHAuthSock,
		)
	}
	if cmd.Debug {
		commandArgs = append(commandArgs, names.Flag(names.Debug))
	}
	command := shellescape.QuoteCommand(commandArgs)
	if cmd.User != "" && cmd.User != "root" && !agent.RunsFixedNonRootUser() {
		command = shellescape.QuoteCommand([]string{"su", "-c", command, cmd.User})
	}
	return command
}

func resolveWorkdir(
	workdir string,
	workspaceClient client2.BaseWorkspaceClient,
) string {
	if workdir != "" {
		return workdir
	}

	if workspaceFolder := resolveMergedWorkspaceFolder(
		workspaceClient,
	); workspaceFolder != "" {
		return workspaceFolder
	}

	return path.Join("/workspaces", workspaceClient.Workspace())
}

func resolveMergedWorkspaceFolder(
	workspaceClient client2.BaseWorkspaceClient,
) string {
	workspaceConfig := workspaceClient.WorkspaceConfig()
	if workspaceConfig == nil || workspaceConfig.Context == "" || workspaceConfig.ID == "" {
		return ""
	}

	result, err := provider.LoadWorkspaceResult(workspaceConfig.Context, workspaceConfig.ID)
	if err != nil {
		log.Warnf("error loading workspace result for workdir resolution: %v", err)
		return ""
	}
	if result == nil || result.MergedConfig == nil {
		return ""
	}

	return result.MergedConfig.WorkspaceFolder
}

type startServicesOptions struct {
	ConfigureDockerCredentials     bool
	ConfigureGitCredentials        bool
	ConfigureGitHubCredentials     bool
	ConfigureGitSSHSignatureHelper bool
	GitSSHSigningKey               string
}

// serviceTarget is the container client and workspace that services run against.
type serviceTarget struct {
	client    *ssh.Client
	workspace *provider.Workspace
}

func (cmd *SSHCmd) startServices(
	ctx context.Context,
	devsyConfig *config.Config,
	target serviceTarget,
	opts startServicesOptions,
) credentials.Readiness {
	containerClient, workspace := target.client, target.workspace
	if cmd.User != "" {
		return tunnel.StartPreparedServices(
			ctx,
			tunnel.RunServicesOptions{
				DevsyConfig:                    devsyConfig,
				ContainerClient:                containerClient,
				User:                           cmd.User,
				ForwardPorts:                   false,
				ExtraPorts:                     nil,
				PlatformOptions:                nil,
				Workspace:                      workspace,
				ConfigureDockerCredentials:     opts.ConfigureDockerCredentials,
				ConfigureGitCredentials:        opts.ConfigureGitCredentials,
				ConfigureGitHubCredentials:     opts.ConfigureGitHubCredentials,
				ConfigureGitSSHSignatureHelper: opts.ConfigureGitSSHSignatureHelper,
				GitSSHSigningKey:               opts.GitSSHSigningKey,
			},
		)
	}
	return credentials.Readiness{GitHubState: "unavailable"}
}

type sshKeepAliveClient interface {
	SendRequest(string, bool, []byte) (bool, []byte, error)
	Close() error
}

type sshKeepAliveOptions struct {
	interval     time.Duration
	probeTimeout time.Duration
	maxFailures  int
}

func startSSHKeepAlive(
	ctx context.Context,
	client sshKeepAliveClient,
	interval time.Duration,
) {
	startSSHKeepAliveWithOptions(ctx, client, sshKeepAliveOptions{
		interval:     interval,
		probeTimeout: sshKeepAliveProbeTimeout,
		maxFailures:  sshKeepAliveMaxFailures,
	})
}

func startSSHKeepAliveWithOptions(
	ctx context.Context,
	client sshKeepAliveClient,
	opts sshKeepAliveOptions,
) {
	ticker := time.NewTicker(opts.interval)
	defer ticker.Stop()
	failures := 0

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var stop bool
			failures, stop = handleKeepAliveTick(ctx, client, opts, failures)
			if stop {
				return
			}
		}
	}
}

func handleKeepAliveTick(
	ctx context.Context,
	client sshKeepAliveClient,
	opts sshKeepAliveOptions,
	failures int,
) (int, bool) {
	err := sendBoundedKeepAlive(ctx, client, opts.probeTimeout)
	if err == nil {
		return 0, false
	}
	if ctx.Err() != nil {
		return failures, true
	}
	log.Errorf("failed to send keepalive: %v", err)
	failures++
	if failures < opts.maxFailures {
		return failures, false
	}
	log.Errorf("SSH keepalive failed %d consecutive times; closing client", failures)
	_ = client.Close()
	return failures, true
}

func sendBoundedKeepAlive(
	ctx context.Context,
	client sshKeepAliveClient,
	timeout time.Duration,
) error {
	result := make(chan error, 1)
	go func() {
		ok, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		result <- checkKeepAliveResponse(ok, err)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("keepalive probe timed out after %s", timeout)
	}
}

// A positive or negative SSH reply proves that the peer is alive. Only a
// transport error means that the keepalive request failed.
func checkKeepAliveResponse(_ bool, err error) error {
	return err
}
