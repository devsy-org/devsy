package workspace

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/machine"
	"github.com/devsy-org/devsy/internal/activity"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/credentials"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/terminal"
	"github.com/devsy-org/devsy/internal/transport"
	"github.com/devsy-org/devsy/internal/tunnel"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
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
	NoStart         bool
	TermMode        string
	InstallTerminfo bool

	Command string
	User    string
	WorkDir string

	keepAliveIntervalSet bool
	dropConnection       context.CancelCauseFunc
	restoreTerminal      func()
	exit                 func(int)
	resume               *stdioResume

	forwardingOnly bool
	Session        string
	forwards       *forwardAttempt
	noActivity     bool

	limited     bool
	environment map[string]string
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
			cmd.keepAliveIntervalSet = cobraCmd.Flags().Changed(names.SSHKeepAliveInterval)
			return cmd.execute(cobraCmd.Context(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}

	cmd.registerFlags(sshCmd)

	return sshCmd
}

func sshUser(ws *provider.Workspace) (string, error) {
	user, err := devssh.GetUser(ws.ID, ws.SSHConfigPath, ws.SSHConfigIncludePath)
	if err != nil || user != "root" {
		return user, err
	}
	result, err := provider.LoadWorkspaceResult(ws.Context, ws.ID)
	if err != nil || result == nil {
		return user, nil //nolint:nilerr // without a saved result the default user stands
	}
	return devcconfig.GetRemoteUser(result), nil
}

// Run runs the command logic.
func (cmd *SSHCmd) run(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	cmd.addPrivateKeysToAgentIfEnabled(ctx, devsyConfig)

	// get user
	if cmd.User == "" {
		var err error
		cmd.User, err = sshUser(client.WorkspaceConfig())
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
	if err := cmd.checkRunning(ctx, client); err != nil {
		return err
	}
	proxyClient, ok := client.(client2.ProxyClient)
	if ok {
		return cmd.startProxyTunnel(ctx, devsyConfig, proxyClient)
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
	cmd.registerRouterFlags(sshCmd)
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
			"Set NAME=VALUE for this session. Overrides --send-env and keeps any '=' in VALUE."),
	)
}

func (cmd *SSHCmd) registerSessionFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.String(
			&cmd.Session,
			names.Session,
			"",
			"Open a named terminal that keeps running after you close it. "+
				"Use the same name to come back.",
		),
		cliflags.String(
			&cmd.Command,
			names.Command,
			"",
			"Run a command in the workspace. Use a separate session for standalone -L or -R forwards.",
		),
		cliflags.String(&cmd.User, names.User, "", "The user of the workspace to use"),
		cliflags.String(&cmd.WorkDir, names.Workdir, "", "The working directory in the container"),
		cliflags.Bool(
			&cmd.Stdio,
			names.Stdio,
			false,
			"If true will tunnel connection through stdout and stdin",
		),
		cliflags.Bool(&cmd.NoStart, names.NoStart, false,
			"Fail instead of starting a workspace that is not running"),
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

func (cmd *SSHCmd) registerRouterFlags(sshCmd *cobra.Command) {
	cliflags.Add(
		sshCmd,
		cliflags.Bool(&cmd.forwardingOnly, names.ForwardingOnly, false,
			"Plain connection for the address router: no services or host credentials").Hidden(),
		cliflags.Bool(&cmd.noActivity, names.NoActivity, false,
			"With --forwarding-only, do not count the connection as workspace activity").Hidden(),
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
		ChangeLastUsed: !cmd.noActivity,
		Owner:          cmd.Owner,
		LocalOnly:      cmd.Stdio,
	})
	if err != nil {
		return err
	}
	if err := cmd.applyForwardingOnly(devsyConfig, client); err != nil {
		return err
	}
	if err := cmd.withholdFromLimited(ctx, devsyConfig, client); err != nil {
		return err
	}
	err = cmd.Run(ctx, devsyConfig, client)
	if cmd.Command != "" && !cmd.Stdio {
		activity.RecordCommand(client.WorkspaceConfig(), cmd.Command, err)
	}
	return err
}

func (cmd *SSHCmd) applyForwardingOnly(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if !cmd.forwardingOnly {
		if cmd.noActivity {
			return fmt.Errorf("--no-activity requires --forwarding-only")
		}
		return nil
	}
	if _, ok := client.(client2.WorkspaceClient); !ok || !cmd.Stdio {
		return fmt.Errorf("--forwarding-only requires --stdio and a provider that runs workspaces")
	}
	restricted.WithholdCredentials(devsyConfig)
	cmd.StartServices, cmd.AgentForwarding, cmd.GPGAgentForwarding = false, false, false
	cmd.ReuseSSHAuthSock, cmd.NoStart = "", true
	return nil
}

func (cmd *SSHCmd) withholdFromLimited(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil {
		return err
	}
	if state == nil {
		project, err := workspace2.DetectComposeLimit(ctx, client)
		if err != nil || project == "" {
			return err
		}
	}
	if err := setSSHAgentForwarding(client, "no"); err != nil {
		log.Warnf("turn off SSH agent forwarding for this limited workspace: %v", err)
	}
	restricted.WithholdCredentials(devsyConfig)
	cmd.AgentForwarding, cmd.GPGAgentForwarding, cmd.ReuseSSHAuthSock = false, false, ""
	cmd.NoStart, cmd.limited = true, true
	return nil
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

func (cmd *SSHCmd) remoteCommand(agent provider.ProviderAgentConfig) string {
	if cmd.Session == "" {
		return cmd.Command
	}
	return strings.Join([]string{
		"exec",
		shellescape.Quote(agent.ContainerInstallPath()),
		cmdInternal,
		terminal.Command,
		cmd.Session,
	}, " ")
}

func (cmd *SSHCmd) validateNamedSession() error {
	if cmd.Session == "" {
		return nil
	}
	if cmd.Command != "" || cmd.Stdio || len(cmd.ForwardPorts) > 0 || cmd.standaloneReverse() {
		return fmt.Errorf("--session opens a terminal, so it takes no --command, --stdio, -L or -R")
	}
	return terminal.ValidateName(cmd.Session)
}

func (cmd *SSHCmd) prepareSession() error {
	if err := cmd.validateNamedSession(); err != nil {
		return err
	}
	if cmd.Command != "" && (len(cmd.ForwardPorts) > 0 || cmd.standaloneReverse()) {
		return fmt.Errorf("run --command and standalone -L or -R forwards in separate SSH sessions")
	}
	envVars := cmd.copiedEnvironment()
	for _, envVar := range cmd.SetEnvVars {
		key, value, ok := strings.Cut(envVar, "=")
		if !ok || key == "" {
			return fmt.Errorf("--set-env requires NAME=VALUE")
		}
		envVars[key] = value
	}
	cmd.environment = envVars
	return nil
}

func (cmd *SSHCmd) copiedEnvironment() map[string]string {
	values := make(map[string]string, len(cmd.SendEnvVars)+len(cmd.SetEnvVars))
	for _, key := range cmd.SendEnvVars {
		if value, ok := os.LookupEnv(key); ok {
			values[key] = value
		}
	}
	return values
}

func (cmd *SSHCmd) checkRunning(ctx context.Context, client client2.BaseWorkspaceClient) error {
	if !cmd.NoStart {
		return nil
	}
	state, err := client.Status(ctx, client2.StatusOptions{ContainerStatus: true})
	if err != nil {
		return fmt.Errorf("check workspace status: %w", err)
	}
	if state != client2.StatusRunning && cmd.limited {
		return fmt.Errorf(
			"%w: %q is limited, start it with 'devsy workspace up %s' so its limit is restored",
			clierr.ErrWorkspaceNotRunning, client.Workspace(), client.Workspace(),
		)
	}
	if state != client2.StatusRunning {
		return fmt.Errorf(
			"%w: %q has status %s", clierr.ErrWorkspaceNotRunning, client.Workspace(), state,
		)
	}
	return nil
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

	if err := cmd.checkRunning(ctx, client); err != nil {
		return err
	}

	// start the workspace
	err = clientimplementation.StartWait(ctx, client, false)
	if err != nil {
		return err
	}

	// tunnel to container
	containerTunnel := tunnel.NewContainerTunnel(client)
	if cmd.NoStart {
		containerTunnel = containerTunnel.RequireRunning()
	}
	if cmd.noActivity {
		containerTunnel = containerTunnel.WithoutConfigRefresh()
	}
	return containerTunnel.
		Run(ctx, func(ctx context.Context, containerClient *ssh.Client) error {
			// we have a connection to the container, make sure others can connect as well
			client.Unlock()

			// start ssh tunnel
			return cmd.startTunnel(ctx, devsyConfig, containerClient, client)
		}, devsyConfig, cmd.environment)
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

	workdir := tunnel.ResolveWorkdir(cmd.WorkDir, workspaceClient)

	log.Debugf("run outer container tunnel")
	server := tunnel.ServerCommandOptions{
		Agent:            tunnel.ResolveAgentConfig(workspaceClient),
		Workdir:          workdir,
		User:             cmd.User,
		ReuseSSHAuthSock: cmd.ReuseSSHAuthSock,
		Untracked:        cmd.noActivity,
	}
	command := tunnel.BuildSSHServerCommand(server)
	if cmd.Stdio {
		server.Token = stdioHostKeyToken(workspaceClient.WorkspaceConfig())
	}

	envVars := cmd.environment
	if len(githubEnv) > 0 {
		envVars = maps.Clone(envVars)
		maps.Copy(envVars, githubEnv)
	}

	if cmd.Stdio {
		return cmd.runStdioTunnel(ctx, containerClient, server, devssh.RunOptions{
			Stderr:  writer,
			EnvVars: envVars,
		})
	}

	params := runInteractiveTunnelSessionParams{
		devsyConfig:     devsyConfig,
		containerClient: containerClient,
		command:         command,
		envVars:         envVars,
		writer:          writer,
		remoteCommand:   cmd.remoteCommand(server.Agent),
	}
	if cmd.resume != nil {
		return cmd.runInteractiveResumable(ctx, server, params)
	}
	return cmd.runInteractiveTunnelSession(ctx, params)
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
	remoteCommand   string
}

func (cmd *SSHCmd) runInteractiveTunnelSession(
	ctx context.Context,
	params runInteractiveTunnelSessionParams,
) error {
	return machine.StartSSHSession(ctx, machine.StartSSHSessionOptions{
		User:     cmd.User,
		Command:  params.remoteCommand,
		Terminal: cmd.Session != "",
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
				go startSSHKeepAliveWithOptions(ctx, params.containerClient, sshKeepAliveOptions{
					interval:     cmd.SSHKeepAliveInterval,
					probeTimeout: sshKeepAliveProbeTimeout,
					maxFailures:  sshKeepAliveMaxFailures,
					onLost:       cmd.connectionLost,
				})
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

	gitCredentials, dockerCredentials := tunnel.CredentialForwarding(devsyConfig, workspaceClient)
	opts := startServicesOptions{
		ConfigureDockerCredentials: dockerCredentials,
		ConfigureGitHubCredentials: devsyConfig.ContextOption(
			config.ContextOptionGitHubCLIForwarding,
		) == config.BoolTrue,
		ConfigureGitCredentials: gitCredentials,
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
	onLost       func()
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
	if opts.onLost != nil {
		opts.onLost()
	}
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
