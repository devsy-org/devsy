package tunnel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/gitsshsigning"
	"github.com/devsy-org/devsy/internal/ide/codeserver"
	"github.com/devsy-org/devsy/internal/ide/openvscode"
	"github.com/devsy-org/devsy/internal/netstat"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"github.com/docker/go-connections/nat"
	"golang.org/x/crypto/ssh"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
)

const (
	defaultExitTimeout = 5 * time.Second
	maxRetrySteps      = 10
	retryDuration      = 1 * time.Second
	retryFactor        = 2.0
	retryJitter        = 0.1
)

// RunServicesOptions contains all options for running services.
type RunServicesOptions struct {
	DevsyConfig                    *config.Config
	ContainerClient                *ssh.Client
	User                           string
	ForwardPorts                   bool
	ExtraPorts                     []string
	Workspace                      *provider.Workspace
	ConfigureDockerCredentials     bool
	ConfigureGitCredentials        bool
	ConfigureGitHubCredentials     bool
	ConfigureGitSSHSignatureHelper bool
	GitSSHSigningKey               string
	HostOwner                      string
	// ExtraListeners holds pre-bound listeners keyed by "host:port" so the
	// helper can skip net.Listen and avoid a probe-to-listen TOCTOU race.
	ExtraListeners map[string]net.Listener
	// DisableIdleTimeout forces a zero idle-shutdown duration regardless of
	// the EXIT_AFTER_TIMEOUT context option. Used by callers reaped
	// out-of-band rather than by idle activity.
	DisableIdleTimeout bool
}

type tunnelServerParams struct {
	opts             RunServicesOptions
	stdoutReader     *os.File
	stdinWriter      *os.File
	forwarder        netstat.Forwarder
	gitSSHSigningKey string
	errChan          chan error
}

// getExitAfterTimeout resolves the per-forward idle-shutdown duration.
// Returns 0 (no idle shutdown) when disableIdleTimeout is set or when
// EXIT_AFTER_TIMEOUT is not true in the active context.
func getExitAfterTimeout(devsyConfig *config.Config, disableIdleTimeout bool) time.Duration {
	if disableIdleTimeout {
		return 0
	}
	if devsyConfig.ContextOption(config.ContextOptionExitAfterTimeout) != config.BoolTrue {
		return 0
	}
	return defaultExitTimeout
}

func createForwarder(
	client *ssh.Client,
	excludedPorts []string,
	resolver PortAttributeResolver,
) *forwarder {
	ports := append([]string{}, excludedPorts...)
	ports = append(ports, fmt.Sprintf("%d", openvscode.DefaultVSCodePort))
	ports = append(ports, fmt.Sprintf("%d", codeserver.DefaultCodeServerPort))
	return newForwarder(client, ports, resolver)
}

// runTunnelServer runs the tunnel server in a goroutine.
func runTunnelServer(ctx context.Context, cancel context.CancelFunc, p tunnelServerParams) {
	defer cancel()
	defer func() { _ = p.stdoutReader.Close() }()
	defer func() { _ = p.stdinWriter.Close() }()
	err := tunnelserver.RunServicesServer(ctx, tunnelserver.ServicesSpec{
		Reader:                 p.stdoutReader,
		Writer:                 p.stdinWriter,
		AllowGitCredentials:    p.opts.ConfigureGitCredentials,
		AllowDockerCredentials: p.opts.ConfigureDockerCredentials,
		Forwarder:              p.forwarder,
		Workspace:              p.opts.Workspace,
		Options: []tunnelserver.Option{
			tunnelserver.WithAllowGitHubCredentials(p.opts.ConfigureGitHubCredentials),
			tunnelserver.WithGitSSHSigningKey(p.gitSSHSigningKey),
		},
	})
	if err != nil {
		p.errChan <- fmt.Errorf("run tunnel server: %w", err)
	}
	close(p.errChan)
}

func resolveGitSSHSigningKey(ctx context.Context, opts RunServicesOptions) string {
	if !opts.ConfigureGitSSHSignatureHelper {
		return ""
	}
	workingDir := ""
	if opts.Workspace != nil {
		workingDir = opts.Workspace.Source.LocalFolder
	}
	return resolveHostGitSSHSigningKey(ctx, opts.GitSSHSigningKey, workingDir)
}

func resolveHostGitSSHSigningKey(
	ctx context.Context,
	explicitKey string,
	workingDir string,
) string {
	if explicitKey != "" {
		return gitsshsigning.ExpandSigningKeyPath(explicitKey)
	}
	format, extracted, err := gitsshsigning.ExtractGitConfiguration(ctx, workingDir)
	if err != nil {
		log.Debugf("failed to extract git configuration: %v", err)
		return ""
	}
	if format != gitsshsigning.GPGFormatSSH || extracted == "" {
		return ""
	}
	return extracted
}

func appendGitSSHSigningKey(command, signingKey string) string {
	if signingKey == "" {
		return command
	}
	encodedKey := base64.StdEncoding.EncodeToString([]byte(signingKey))
	return command + fmt.Sprintf(" --git-user-signing-key %s", encodedKey)
}

func addGitSSHSigningKey(
	ctx context.Context,
	command string,
	explicitKey string,
	workingDir string,
) string {
	signingKey := resolveHostGitSSHSigningKey(ctx, explicitKey, workingDir)
	return appendGitSSHSigningKey(command, signingKey)
}

func buildCredentialsCommand(ctx context.Context, opts RunServicesOptions) string {
	return formatCredentialsCommand(opts, resolveGitSSHSigningKey(ctx, opts))
}

func formatCredentialsCommand(opts RunServicesOptions, gitSSHSigningKey string) string {
	command := fmt.Sprintf(
		"%s internal agent container credentials-server --user %s",
		shellescape.Quote(config.ContainerDevsyHelperLocation),
		shellescape.Quote(opts.User),
	)
	if opts.ConfigureGitCredentials {
		command += " --configure-git-helper"
	}
	if opts.ConfigureGitHubCredentials {
		command += " --host-owner " + shellescape.Quote(opts.HostOwner)
		command += " --configure-github-helper"
	}
	command = appendGitSSHSigningKey(command, gitSSHSigningKey)
	if opts.ConfigureDockerCredentials {
		command += " --configure-docker-helper"
	}
	if opts.ForwardPorts {
		command += " --forward-ports"
	}
	command += log.ForwardFlagString()
	return command
}

// runServicesIteration performs one iteration of the retry loop.
func runServicesIteration(
	ctx context.Context,
	opts RunServicesOptions,
	excludedPorts []string,
	resolver PortAttributeResolver,
) error {
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = stdoutWriter.Close() }()

	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		_ = stdoutReader.Close()
		return err
	}
	defer func() { _ = stdinReader.Close() }()

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var ports netstat.Forwarder
	if opts.ForwardPorts {
		auto := createForwarder(opts.ContainerClient, excludedPorts, resolver)
		defer auto.close()
		ports = auto
	}
	gitSSHSigningKey := resolveGitSSHSigningKey(ctx, opts)

	errChan := make(chan error, 1)
	go runTunnelServer(cancelCtx, cancel, tunnelServerParams{
		opts:             opts,
		stdoutReader:     stdoutReader,
		stdinWriter:      stdinWriter,
		forwarder:        ports,
		gitSSHSigningKey: gitSSHSigningKey,
		errChan:          errChan,
	})

	writer, writerDone := log.PipeJSONStream()
	defer func() {
		_ = writer.Close()
		<-writerDone
	}()

	command := formatCredentialsCommand(opts, gitSSHSigningKey)
	diagnostic := &boundedPreparationOutput{}

	err = devssh.Run(cancelCtx, devssh.RunOptions{
		Client:  opts.ContainerClient,
		Command: command,
		Stdin:   stdinReader,
		Stdout:  stdoutWriter,
		Stderr:  io.MultiWriter(writer, diagnostic),
	})
	if err != nil {
		// Preserve the SSH startup error. The server can send its one result
		// to the buffered channel even if this caller returns first.
		return classifyServicesStartupError(err, diagnostic)
	}
	return <-errChan
}

// RunServices forwards the ports for a given workspace and uses its SSH client
// to run the credentials server remotely and the services server locally to
// communicate with the container.
func RunServices(ctx context.Context, opts RunServicesOptions) error {
	if opts.HostOwner == "" {
		opts.HostOwner = hostCredentialOwner()
	}
	exitAfterTimeout := getExitAfterTimeout(opts.DevsyConfig, opts.DisableIdleTimeout)

	fp := portForwardParams{
		containerClient:  opts.ContainerClient,
		extraPorts:       opts.ExtraPorts,
		exitAfterTimeout: exitAfterTimeout,
		extraListeners:   opts.ExtraListeners,
	}

	result, err := getContainerResult(ctx, fp)
	if err != nil {
		return err
	}
	forwardCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	excludedPorts := forwardDevContainerPorts(forwardCtx, fp, result)

	resolver := buildPortAttributeResolver(result)

	return retry.OnError(wait.Backoff{
		Steps:    maxRetrySteps,
		Duration: retryDuration,
		Factor:   retryFactor,
		Jitter:   retryJitter,
	}, func(err error) bool {
		return ctx.Err() == nil
	}, func() error {
		return runOptionalGitHubServices(ctx, opts, func(current RunServicesOptions) error {
			return runServicesIteration(ctx, current, excludedPorts, resolver)
		})
	})
}

func runOptionalGitHubServices(
	ctx context.Context,
	opts RunServicesOptions,
	run func(RunServicesOptions) error,
) error {
	err := run(opts)
	if !errors.Is(err, errUnsupportedGitHubServiceOptions) ||
		!opts.ConfigureGitHubCredentials || ctx.Err() != nil {
		return err
	}
	log.Debug("GitHub credential service unavailable; retrying other credential services")
	opts.ConfigureGitHubCredentials = false
	opts.HostOwner = ""
	return run(opts)
}

var errUnsupportedGitHubServiceOptions = errors.New(
	"agent does not support GitHub credential service options",
)

func classifyServicesStartupError(err error, diagnostic *boundedPreparationOutput) error {
	var exit *devssh.ExitError
	if !errors.As(err, &exit) || exit.ExitCode == 0 || diagnostic.overflow {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(diagnostic.data))
	for {
		var record struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		}
		if decoder.Decode(&record) != nil {
			return err
		}
		if record.Kind != "error" {
			continue
		}
		switch record.Message {
		case "unknown flag: --host-owner", "unknown flag: --configure-github-helper":
			return fmt.Errorf("%w: %w", errUnsupportedGitHubServiceOptions, err)
		}
	}
}

// buildPortAttributeResolver loads port attributes from the container result.
func buildPortAttributeResolver(result *config2.Result) PortAttributeResolver {
	if result == nil || result.MergedConfig == nil {
		return nil
	}
	mc := result.MergedConfig
	if len(mc.PortsAttributes) == 0 && mc.OtherPortsAttributes == nil {
		return nil
	}
	return NewPortAttributeResolver(mc.PortsAttributes, mc.OtherPortsAttributes)
}

// portForwardParams contains parameters for port forwarding.
type portForwardParams struct {
	containerClient  *ssh.Client
	extraPorts       []string
	exitAfterTimeout time.Duration
	extraListeners   map[string]net.Listener
}

// forwardDevContainerPorts forwards all the ports defined in the devcontainer.json.
func forwardDevContainerPorts(
	ctx context.Context,
	p portForwardParams,
	result *config2.Result,
) []string {
	excludedPorts := forwardExtraPorts(ctx, p)
	excludedPorts = append(excludedPorts, forwardAppPorts(ctx, p, result)...)
	excludedPorts = append(excludedPorts, forwardConfigPorts(ctx, p, result)...)

	return excludedPorts
}

// getContainerResult retrieves and parses the container result.
func getContainerResult(ctx context.Context, p portForwardParams) (*config2.Result, error) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	err := devssh.Run(ctx, devssh.RunOptions{
		Client:  p.containerClient,
		Command: config.ReadDevContainerResultCommand(),
		Stdout:  stdout,
		Stderr:  stderr,
	})
	if err != nil {
		return nil, fmt.Errorf(
			"retrieve container result: %s\n%s: %w",
			stdout.String(),
			stderr.String(),
			err,
		)
	}

	result := &config2.Result{}
	err = json.Unmarshal(stdout.Bytes(), result)
	if err != nil {
		return nil, fmt.Errorf("error parsing container result %s: %w", stdout.String(), err)
	}
	log.Debugf("parsed container result")

	return result, nil
}

// forwardExtraPorts forwards extra ports specified by the user.
func forwardExtraPorts(ctx context.Context, p portForwardParams) []string {
	forwardedPorts := []string{}
	for _, port := range p.extraPorts {
		forwardedPorts = append(forwardedPorts, forwardPort(ctx, singlePortForwardParams{
			containerClient:  p.containerClient,
			port:             port,
			exitAfterTimeout: p.exitAfterTimeout,
			extraListeners:   p.extraListeners,
		})...)
	}
	return forwardedPorts
}

// forwardAppPorts forwards application ports from the devcontainer config.
func forwardAppPorts(ctx context.Context, p portForwardParams, result *config2.Result) []string {
	forwardedPorts := []string{}
	if result == nil || result.MergedConfig == nil {
		return forwardedPorts
	}
	for _, port := range result.MergedConfig.AppPort {
		forwardedPorts = append(forwardedPorts, forwardPort(ctx, singlePortForwardParams{
			containerClient:  p.containerClient,
			port:             port,
			exitAfterTimeout: 0,
		})...)
	}
	return forwardedPorts
}

// forwardConfigPorts forwards ports from the forwardPorts configuration.
func forwardConfigPorts(ctx context.Context, p portForwardParams, result *config2.Result) []string {
	var excludedPorts []string
	if result == nil || result.MergedConfig == nil {
		return nil
	}
	var pending []configPort
	for _, port := range result.MergedConfig.ForwardPorts {
		host, portNumber, err := parseForwardPort(port)
		if err != nil {
			log.Debugf("error parsing forwardPort %s: %v", port, err)
			continue
		}

		local := strconv.FormatInt(portNumber, 10)
		if slices.Contains(excludedPorts, local) {
			continue
		}
		excludedPorts = append(excludedPorts, local)
		forward := configPort{
			spec:   port,
			local:  local,
			remote: net.JoinHostPort(host, local),
			attr:   configPortAttribute(result.MergedConfig, port, int(portNumber)),
		}
		warnIfElevationNeeded(local, forward.attr)
		if !tryConfigPort(ctx, p.containerClient, forward) {
			log.Warnf("Port %s unavailable, retrying forward to %s", local, forward.remote)
			pending = append(pending, forward)
		}
	}
	if len(pending) > 0 {
		go retryConfigPorts(ctx, p.containerClient, pending)
	}
	return excludedPorts
}

func retryConfigPorts(ctx context.Context, client *ssh.Client, pending []configPort) {
	for len(pending) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryDuration):
			pending = slices.DeleteFunc(pending, func(port configPort) bool {
				return tryConfigPort(ctx, client, port)
			})
		}
	}
}

func tryConfigPort(ctx context.Context, client *ssh.Client, port configPort) bool {
	const wsaAddrInUse = syscall.Errno(10048)
	err := startConfigPortForward(ctx, client, port)
	if errors.Is(err, syscall.EADDRINUSE) ||
		(runtime.GOOS == "windows" && errors.Is(err, wsaAddrInUse)) {
		return false
	}
	if err != nil && ctx.Err() == nil {
		log.Errorf("error port forwarding %s: %v", port.spec, err)
	}
	return true
}

type configPort struct {
	spec   string
	local  string
	remote string
	attr   config2.PortAttribute
}

func configPortAttribute(
	mc *config2.MergedDevContainerConfig,
	spec string,
	port int,
) config2.PortAttribute {
	if attr, ok := mc.PortsAttributes[spec]; ok {
		return attr
	}
	return config2.ResolvePortAttribute(port, mc.PortsAttributes, mc.OtherPortsAttributes)
}

func startConfigPortForward(ctx context.Context, client *ssh.Client, port configPort) error {
	log.Debugf("forward port %s", port.spec)
	listener, err := listenForwardPort(ctx, port.local, port.attr)
	if err != nil {
		return err
	}
	logStartForwarding(port.local, port.attr)
	go func() {
		if err := devssh.PortForwardWithListener(ctx, client, devssh.ForwardOpts{
			Listener:   listener,
			RemoteAddr: port.remote,
		}); err != nil {
			log.Errorf("error port forwarding %s: %v", port.spec, err)
		}
	}()

	if port.attr.IsOpenBrowserAction() {
		go openPortInBrowser(ctx, port.local, port.attr)
	}
	return nil
}

// singlePortForwardParams contains parameters for forwarding a single port.
type singlePortForwardParams struct {
	containerClient  *ssh.Client
	port             string
	exitAfterTimeout time.Duration
	extraListeners   map[string]net.Listener
}

// forwardPort forwards a single port specification.
func forwardPort(ctx context.Context, p singlePortForwardParams) []string {
	parsed, err := nat.ParsePortSpec(p.port)
	if err != nil {
		log.Debugf("error parsing appPort %s: %v", p.port, err)
		return nil
	}

	// try to forward
	forwardedPorts := []string{}
	for _, parsedPort := range parsed {
		if parsedPort.Binding.HostIP == "" {
			parsedPort.Binding.HostIP = "localhost"
		}
		if parsedPort.Binding.HostPort == "" {
			parsedPort.Binding.HostPort = parsedPort.Port.Port()
		}
		go func(parsedPort nat.PortMapping) {
			// do the forward
			hostAddr := parsedPort.Binding.HostIP + ":" + parsedPort.Binding.HostPort
			containerAddr := "localhost:" + parsedPort.Port.Port()
			log.Debugf("forward port %s to %s", hostAddr, containerAddr)
			var err error
			if listener, ok := p.extraListeners[hostAddr]; ok && listener != nil {
				err = devssh.PortForwardWithListener(
					ctx,
					p.containerClient,
					devssh.ForwardOpts{
						Listener:         listener,
						RemoteAddr:       containerAddr,
						ExitAfterTimeout: p.exitAfterTimeout,
					},
				)
			} else {
				err = devssh.PortForward(
					ctx,
					p.containerClient,
					devssh.PortForwardOpts{
						LocalNetwork:     tcp,
						LocalAddr:        hostAddr,
						RemoteNetwork:    tcp,
						RemoteAddr:       containerAddr,
						ExitAfterTimeout: p.exitAfterTimeout,
					},
				)
			}
			if err != nil {
				log.Errorf(
					"error port forwarding %s:%s to %s: %v",
					parsedPort.Binding.HostIP,
					parsedPort.Binding.HostPort,
					parsedPort.Port.Port(),
					err,
				)
			}
		}(parsedPort)

		forwardedPorts = append(forwardedPorts, parsedPort.Binding.HostPort)
	}

	return forwardedPorts
}

// parseForwardPort parses a port specification into host and port number.
func parseForwardPort(port string) (string, int64, error) {
	tokens := strings.Split(port, ":")

	if len(tokens) == 1 {
		portNum, err := strconv.ParseInt(tokens[0], 10, 64)
		if err != nil {
			return "", 0, fmt.Errorf("invalid port number %q: %w", port, err)
		}
		return "localhost", portNum, nil
	}

	if len(tokens) == 2 {
		portNum, err := strconv.ParseInt(tokens[1], 10, 64)
		if err != nil {
			return "", 0, fmt.Errorf("invalid port number in %q: %w", port, err)
		}
		return tokens[0], portNum, nil
	}

	return "", 0, fmt.Errorf(
		"invalid forwardPorts port format %q (expected 'port' or 'host:port')",
		port,
	)
}
