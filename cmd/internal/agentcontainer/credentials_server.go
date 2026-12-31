package agentcontainer

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"syscall"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/credentials"
	"github.com/devsy-org/devsy/internal/dockercredentials"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/ghcredentials"
	"github.com/devsy-org/devsy/internal/gitcredentials"
	"github.com/devsy-org/devsy/internal/gitsshsigning"
	"github.com/devsy-org/devsy/internal/netstat"
	"github.com/devsy-org/devsy/pkg/config"
	devconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

// CredentialsServerCmd holds the cmd flags.
type CredentialsServerCmd struct {
	*flags.GlobalFlags

	User      string
	HostOwner string

	ConfigureGitHelper    bool
	ConfigureGitHubHelper bool
	ConfigureDockerHelper bool

	ForwardPorts      bool
	GitUserSigningKey string
}

// NewCredentialsServerCmd creates a new command.
func NewCredentialsServerCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &CredentialsServerCmd{
		GlobalFlags: flags,
	}
	credentialsServerCmd := &cobra.Command{
		Use:   "credentials-server",
		Short: "Starts a credentials server",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			port, err := credentials.GetPort()
			if err != nil {
				return err
			}

			return cmd.Run(c.Context(), port)
		},
	}
	cliflags.Add(
		credentialsServerCmd,
		cliflags.String(&cmd.HostOwner, "host-owner", "manual", "Nonsecret host connection owner"),
		cliflags.Bool(
			&cmd.ConfigureGitHubHelper,
			"configure-github-helper",
			false,
			"If true will configure GitHub CLI authentication forwarding",
		),
		cliflags.Bool(
			&cmd.ConfigureGitHelper,
			names.ConfigureGitHelper,
			false,
			"If true will configure git helper",
		),
		cliflags.Bool(
			&cmd.ConfigureDockerHelper,
			names.ConfigureDockerHelper,
			false,
			"If true will configure docker helper",
		),
		cliflags.Bool(
			&cmd.ForwardPorts,
			names.ForwardPorts,
			false,
			"If true will automatically try to forward open ports within the container",
		),
		cliflags.String(&cmd.GitUserSigningKey, names.GitUserSigningKey, "", ""),
		cliflags.String(&cmd.User, names.User, "", "The user to use"),
	)
	_ = credentialsServerCmd.MarkFlagRequired(names.User)

	return credentialsServerCmd
}

// Run runs the command logic.
func (cmd *CredentialsServerCmd) Run(ctx context.Context, port int) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ln, err := cmd.claimPort(ctx, port)
	if err != nil {
		if errors.Is(err, errPortOwnedByAnotherSession) {
			cmd.logPortOwnedByAnotherSession(ctx, port)
			return nil
		}
		return err
	}
	defer func() { _ = ln.Close() }()

	tunnelClient, err := tunnelserver.NewTunnelClient(
		cancelOnReadError(os.Stdin, cancel),
		os.Stdout,
	)
	if err != nil {
		return fmt.Errorf("error creating tunnel client: %w", err)
	}

	if _, err := tunnelClient.Ping(runCtx, &tunnel.Empty{}); err != nil {
		return fmt.Errorf("ping client: %w", err)
	}

	cmd.maybeForwardPorts(runCtx, tunnelClient)
	status := cmd.readiness(runCtx, port)
	serverDone := make(chan error, 1)
	go func() { serverDone <- credentials.RunPreparedCredentialsServer(runCtx, ln, tunnelClient, status) }()

	if err := cmd.configureDockerHelper(port); err != nil {
		log.Warnf("Docker credentials setup unavailable: %v", err)
	}

	if err := configureGitUserLocally(runCtx, cmd.User, tunnelClient); err != nil {
		log.Warnf("error configuring git user: %v", err)
	}

	cleanupGitHelper, err := cmd.configureGitCredentialHelper(runCtx, port)
	if err != nil {
		log.Warnf("Git credentials setup unavailable: %v", err)
	}
	defer cleanupGitHelper()

	cleanupGitSigning := cmd.configureGitSigningKey()
	defer cleanupGitSigning()

	return <-serverDone
}

type tunnelReader struct {
	reader io.Reader
	cancel context.CancelFunc
}

func cancelOnReadError(reader io.Reader, cancel context.CancelFunc) io.Reader {
	return &tunnelReader{reader: reader, cancel: cancel}
}

func (r *tunnelReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil {
		r.cancel()
	}
	return n, err
}

func (cmd *CredentialsServerCmd) readiness(ctx context.Context, port int) credentials.Readiness {
	githubState := "disabled"
	if cmd.ConfigureGitHubHelper {
		result, err := ghcredentials.Install(ctx, port, cmd.User)
		githubState = result.Status
		if err != nil {
			log.Warnf("GitHub CLI wrapper installation unavailable: %v", err)
		}
	}
	return credentials.Readiness{
		Version:       credentials.ReadinessVersion,
		Owner:         cmd.User,
		HostOwner:     cmd.HostOwner,
		Instance:      rand.Text(),
		GitHubAllowed: cmd.ConfigureGitHubHelper,
		GitHubState:   githubState,
	}
}

// errPortOwnedByAnotherSession marks a bind failure as another session
// already owning the port, not a real error.
var errPortOwnedByAnotherSession = errors.New("credentials server port owned by another session")

// claimPort binds port and returns the listener, holding it exclusively so
// no other session can bind the same port until the caller closes it (or
// hands it to RunCredentialsServerWithListener). Only one session's
// credentials-server can hold this port at a time.
func claimPort(port int) (net.Listener, error) {
	addr := net.JoinHostPort("localhost", strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, fmt.Errorf("%w: %w", errPortOwnedByAnotherSession, err)
		}
		return nil, fmt.Errorf("port %d not available: %w", port, err)
	}
	return ln, nil
}

func (cmd *CredentialsServerCmd) logPortOwnedByAnotherSession(ctx context.Context, port int) {
	owner, err := credentials.FetchOwner(ctx, port)
	switch {
	case err != nil:
		log.Debugf(
			"skipping credentials server for user %s: port %d is taken and its owner could not be determined: %v",
			cmd.User,
			port,
			err,
		)
	case owner == "" || owner == cmd.User:
		log.Debugf(
			"skipping credentials server for user %s: another session already provides it on port %d",
			cmd.User,
			port,
		)
	default:
		log.Warnf(
			"credentials server for user %s was not started: port %d is already owned by user %s's session; "+
				"git/docker/signing credential helpers for %s will not work until that session ends",
			cmd.User,
			port,
			owner,
			cmd.User,
		)
	}
}

func (cmd *CredentialsServerCmd) maybeForwardPorts(
	ctx context.Context,
	tunnelClient tunnel.TunnelClient,
) {
	if !cmd.ForwardPorts {
		return
	}
	go func() {
		log.Debugf("start watching & forwarding open ports")
		if err := forwardPorts(ctx, tunnelClient); err != nil {
			log.Errorf("error forwarding ports: %v", err)
		}
	}()
}

func (cmd *CredentialsServerCmd) configureDockerHelper(port int) error {
	if !cmd.ConfigureDockerHelper {
		return nil
	}
	return dockercredentials.ConfigureCredentialsContainer(cmd.User, port)
}

func (cmd *CredentialsServerCmd) configureGitCredentialHelper(
	ctx context.Context,
	port int,
) (func(), error) {
	noop := func() {}
	if !cmd.ConfigureGitHelper {
		return noop, nil
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return noop, err
	}
	if err := gitcredentials.ConfigureHelper(ctx, binaryPath, cmd.User, port); err != nil {
		return noop, fmt.Errorf("configure git helper: %w", err)
	}

	cleanupCtx := context.WithoutCancel(ctx)
	userName := cmd.User
	return func() {
		_ = gitcredentials.RemoveHelper(cleanupCtx, userName)
	}, nil
}

func (cmd *CredentialsServerCmd) configureGitSigningKey() func() {
	noop := func() {}
	if cmd.GitUserSigningKey == "" {
		return noop
	}

	decodedKey, err := base64.StdEncoding.DecodeString(cmd.GitUserSigningKey)
	if err != nil {
		log.Errorf("failed to decode git SSH signing key, signing will be unavailable: %v", err)
		return noop
	}

	if err := gitsshsigning.ConfigureHelper(cmd.User, string(decodedKey)); err != nil {
		log.Errorf(
			"failed to configure git SSH signature helper, signing will be unavailable: %v",
			err,
		)
		return noop
	}

	userName := cmd.User
	return func() {
		_ = gitsshsigning.RemoveHelper(userName)
	}
}

func configureGitUserLocally(
	ctx context.Context,
	userName string,
	client tunnel.TunnelClient,
) error {
	localGitUser, err := gitcredentials.GetUser(ctx, userName, "")
	if err != nil {
		return err
	}
	if localGitUser.Name != "" && localGitUser.Email != "" {
		return nil
	}

	gitUser, err := fetchRemoteGitUser(ctx, client)
	if err != nil {
		return err
	}

	clearKnownGitUserFields(localGitUser, gitUser)

	if err := gitcredentials.SetUser(ctx, userName, gitUser); err != nil {
		return fmt.Errorf("set git user & email: %w", err)
	}

	return nil
}

func fetchRemoteGitUser(
	ctx context.Context,
	client tunnel.TunnelClient,
) (*gitcredentials.GitUser, error) {
	response, err := client.GitUser(ctx, &tunnel.Empty{})
	if err != nil {
		return nil, fmt.Errorf("retrieve git user: %w", err)
	}

	gitUser := &gitcredentials.GitUser{}
	if err := json.Unmarshal([]byte(response.Message), gitUser); err != nil {
		return nil, fmt.Errorf("decode git user: %w", err)
	}

	return gitUser, nil
}

func clearKnownGitUserFields(local, remote *gitcredentials.GitUser) {
	if local.Name != "" {
		remote.Name = ""
	}
	if local.Email != "" {
		remote.Email = ""
	}
}

func forwardPorts(ctx context.Context, client tunnel.TunnelClient) error {
	opts := portOptionsFromResult()
	return netstat.NewWatcher(&forwarder{ctx: ctx, client: client}, opts...).Run(ctx)
}

func readPortResult() ([]byte, error) {
	primary, _ := os.ReadFile(config.DevContainerResultSelectorPath)
	if string(primary) != config.DevContainerResultPath {
		fallback, _ := os.ReadFile(config.DevContainerResultFallbackSelectorPath)
		if string(fallback) == config.DevContainerResultFallbackPath {
			return os.ReadFile(config.DevContainerResultFallbackPath)
		}
	}
	return os.ReadFile(config.DevContainerResultPath)
}

func portOptionsFromResult() []netstat.WatcherOption {
	raw, err := readPortResult()
	if err != nil {
		log.Debugf("could not read result for port attributes: %v", err)
		return nil
	}
	result := &devconfig.Result{}
	if err := json.Unmarshal(raw, result); err != nil {
		log.Debugf("could not parse result for port attributes: %v", err)
		return nil
	}
	mc := result.MergedConfig
	if mc == nil || (len(mc.PortsAttributes) == 0 && mc.OtherPortsAttributes == nil) {
		return nil
	}
	rules := devconfig.NewPortRules(mc.PortsAttributes, mc.OtherPortsAttributes)
	resolve := listenerResolver(rules)
	if rules.HasPatterns() {
		return []netstat.WatcherOption{netstat.WithPortAttributes(resolve)}
	}
	return []netstat.WatcherOption{netstat.WithNumericPortAttributes(resolve)}
}

type forwarder struct {
	ctx context.Context

	client tunnel.TunnelClient
}

// Forward relays the auto-discovered port to the client over gRPC.
func (f *forwarder) Forward(port string, attr netstat.PortForwardAttribute) error {
	if attr.Label != "" {
		log.Debugf("forwarding port %s (%s, protocol=%s)", port, attr.Label, attr.Protocol)
	}
	_, err := f.client.ForwardPort(f.ctx, &tunnel.ForwardPortRequest{
		Port: port, ProcessPattern: attr.ProcessPattern,
	})
	return err
}

func (f *forwarder) StopForward(port string) error {
	_, err := f.client.StopForwardPort(f.ctx, &tunnel.StopForwardPortRequest{Port: port})
	return err
}
