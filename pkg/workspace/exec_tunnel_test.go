package workspace

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/stdio"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"golang.org/x/crypto/ssh"
)

const testExecCat = "cat"

type tunnelExecSuite struct{ suite.Suite }

func TestTunnelExecSuite(t *testing.T) { suite.Run(t, new(tunnelExecSuite)) }

type tunnelWorkspaceClient struct {
	client.WorkspaceClient
	workspace *provider.Workspace
	info      provider.ProviderAgentConfig
	machine   *provider.Machine
	state     client.Status
	statusErr error
}

func (c *tunnelWorkspaceClient) WorkspaceConfig() *provider.Workspace { return c.workspace }
func (c *tunnelWorkspaceClient) Workspace() string                    { return c.workspace.ID }

func (c *tunnelWorkspaceClient) AgentInfo(
	provider.CLIOptions,
) (string, *provider.AgentWorkspaceInfo, error) {
	return "", &provider.AgentWorkspaceInfo{Agent: c.info, Machine: c.machine}, nil
}

func (c *tunnelWorkspaceClient) Status(
	context.Context,
	client.StatusOptions,
) (client.Status, error) {
	return c.state, c.statusErr
}

func (s *tunnelExecSuite) TestRoutesAgentRuntimesWithoutLocalExecutable() {
	for _, driver := range []string{
		provider.ExternalDriver,
		provider.MicrosandboxDriver,
		provider.KubernetesDriver,
		provider.DockerDriver,
	} {
		s.Run(driver, func() {
			c := &tunnelWorkspaceClient{
				workspace: &provider.Workspace{ID: "remote"},
				info:      provider.ProviderAgentConfig{Driver: driver, Local: "false"},
			}
			resolved, err := NewWorkspaceRuntime(&config.Config{}, c, "")
			s.Require().NoError(err)
			s.Require().IsType(&tunnelRuntime{}, resolved)
			s.Equal(driver == provider.KubernetesDriver, resolved.(*tunnelRuntime).requireRunning)
			_, err = NewWorkspaceRuntime(&config.Config{}, c, "docker")
			s.ErrorContains(err, "cannot override")
		})
	}
	c := &tunnelWorkspaceClient{
		workspace: &provider.Workspace{},
		info:      provider.ProviderAgentConfig{Local: types.StrBool(config.BoolTrue)},
	}
	resolved, err := NewWorkspaceRuntime(&config.Config{}, c, "")
	s.Require().NoError(err)
	s.IsType(&DockerRuntime{}, resolved)
}

func (s *tunnelExecSuite) TestRoutesRemoteDockerHostsThroughTheAgent() {
	for _, driver := range []string{"", provider.DockerDriver} {
		c := &tunnelWorkspaceClient{
			workspace: &provider.Workspace{ID: "remote-host"},
			info:      provider.ProviderAgentConfig{Driver: driver},
		}
		resolved, err := NewWorkspaceRuntime(&config.Config{}, c, "")
		s.Require().NoError(err)
		s.Require().IsType(&tunnelRuntime{}, resolved)
		s.False(resolved.(*tunnelRuntime).requireExisting)
	}
}

func (s *tunnelExecSuite) TestFindRequiresRunningOwnedWorkspaceAndMetadata() {
	s.T().Setenv(config.EnvHome, s.T().TempDir())
	config.ResetPathManager()
	s.T().Cleanup(config.ResetPathManager)
	ws := &provider.Workspace{ID: "exec-fixture", Context: config.DefaultContext}
	s.Require().NoError(provider.SaveWorkspaceConfig(ws))
	c := &tunnelWorkspaceClient{workspace: ws, state: client.StatusStopped}
	r := &tunnelRuntime{client: c}
	_, err := r.FindRunning(s.T().Context(), ws.ID, nil)
	s.ErrorContains(err, "not running")
	c.state = client.StatusRunning
	_, err = r.FindRunning(s.T().Context(), "different-workspace", nil)
	s.ErrorContains(err, "does not match")
	_, err = r.FindRunning(s.T().Context(), ws.ID, nil)
	s.ErrorContains(err, "no saved container result")
	details := &devcconfig.ContainerDetails{ID: "native-vm"}
	details.Config.Labels = map[string]string{"team": "owned"}
	s.Require().
		NoError(provider.SaveWorkspaceResult(ws, &devcconfig.Result{ContainerDetails: details}))
	found, err := r.FindRunning(s.T().Context(), ws.ID, []string{"team=owned"})
	s.Require().NoError(err)
	s.Equal(details, found)
	found, err = findWorkspaceContainer(s.T().Context(), r, ws, []string{"team=owned"})
	s.Require().NoError(err)
	s.Equal(details, found)
	for _, label := range append(
		devcconfig.GetDockerLabelForID(devcontainer.GetRunnerIDFromWorkspace(ws)), "team=other",
	) {
		_, err = findWorkspaceContainer(s.T().Context(), r, ws, []string{label})
		s.Require().ErrorContains(err, "does not match label")
	}
	_, err = r.FindRunning(s.T().Context(), ws.ID, []string{"team=other"})
	s.ErrorContains(err, "does not match label")
	_, err = r.FindRunning(s.T().Context(), ws.ID, []string{"missing="})
	s.ErrorContains(err, "does not match label")
	c.statusErr = errors.New("provider status unavailable")
	_, err = r.FindRunning(s.T().Context(), ws.ID, nil)
	s.ErrorIs(err, c.statusErr)
}

func (s *tunnelExecSuite) TestCommandPreservesLiteralArgvStreamsEnvironmentAndDirectory() {
	if runtime.GOOS == execTestWindowsOS {
		s.T().Skip("POSIX guest shell contract")
	}
	dir := s.T().TempDir()
	req := ExecRequest{
		Target:  ContainerTarget{User: "developer"},
		Workdir: dir,
		Env:     map[string]string{"EXEC_VALUE": "literal $HOME; 'value'"},
		Argv: []string{
			"sh",
			"-c",
			`printf '%s\n' "$PWD" "$EXEC_VALUE" "$1" "$2" "$3"; cat; printf 'guest stderr' >&2; exit 17`,
			"sh",
			"space value",
			"",
			"$(touch should-not-exist); quote ' and \"",
		},
	}
	command, err := tunnelExecCommand(req)
	s.Require().NoError(err)
	// #nosec G204 -- test-owned directory and fixed literal argv exercise guest shell quoting
	cmd := exec.CommandContext(s.T().Context(), "sh", "-c", command)
	cmd.Stdin = bytes.NewBufferString("guest stdin")
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	s.Require().ErrorAs(err, &exit)
	s.Equal(17, exit.ExitCode())
	s.Equal(
		dir+"\nliteral $HOME; 'value'\nspace value\n\n$(touch should-not-exist); quote ' and \"\nguest stdin",
		out.String(),
	)
	s.Equal("guest stderr", stderr.String())
	s.NoFileExists(dir + "/should-not-exist")
	_, err = tunnelExecCommand(ExecRequest{})
	s.ErrorContains(err, "nonempty executable")
}

func (s *tunnelExecSuite) TestSSHSessionPreservesGuestExitStatus() {
	for _, code := range []uint32{0, 17, 129, 130, 143} {
		s.Run(fmt.Sprint(code), func() {
			session := execTestSSHSession(s.T(), func(channel ssh.Channel) {
				_, _ = channel.SendRequest(
					"exit-status",
					false,
					ssh.Marshal(struct{ Status uint32 }{code}),
				)
			})
			err := runTunnelExecSession(s.T().Context(), session, ExecRequest{}, "guest-command")
			if code == 0 {
				s.NoError(err)
				return
			}
			var exit *ssh.ExitError
			s.Require().ErrorAs(err, &exit)
			s.Equal(int(code), exit.ExitStatus())
		})
	}
}

func (s *tunnelExecSuite) TestTunnelExecOutcomeKeepsGuestExitAfterLateCancellation() {
	ctx, cancel := context.WithCancel(s.T().Context())
	session := execTestSSHSession(s.T(), func(channel ssh.Channel) {
		_, _ = channel.SendRequest(
			"exit-status",
			false,
			ssh.Marshal(struct{ Status uint32 }{130}),
		)
	})
	guestErr := runTunnelExecSession(ctx, session, ExecRequest{}, "guest-command")
	s.Require().Error(guestErr)
	var exit *ssh.ExitError
	s.Require().ErrorAs(guestErr, &exit)

	cancel()
	code, err := resolveTunnelExecOutcome(ctx, guestErr)
	s.NoError(err)
	s.Equal(130, code)

	joinedErr := errors.Join(fmt.Errorf("guest command: %w", guestErr), context.Canceled)
	code, err = resolveTunnelExecOutcome(ctx, joinedErr)
	s.Equal(-1, code)
	s.ErrorIs(err, context.Canceled)
	s.ErrorAs(err, &exit)

	joinedDeadlineErr := errors.Join(
		fmt.Errorf("guest command: %w", guestErr),
		context.DeadlineExceeded,
	)
	code, err = resolveTunnelExecOutcome(context.Background(), joinedDeadlineErr)
	s.Equal(-1, code)
	s.ErrorIs(err, context.DeadlineExceeded)
	s.ErrorAs(err, &exit)

	transportCtx, cancelTransport := context.WithCancel(s.T().Context())
	cancelTransport()
	code, err = resolveTunnelExecOutcome(transportCtx, errors.New("tunnel closed"))
	s.Equal(-1, code)
	s.ErrorIs(err, context.Canceled)
}

func (s *tunnelExecSuite) TestSSHTransportFailureDoesNotEchoEnvironmentValues() {
	session := execTestSSHSession(s.T(), func(ssh.Channel) {})
	command, err := tunnelExecCommand(
		ExecRequest{
			Env:  map[string]string{"PRIVATE_VALUE": "remote-only-canary-14928"},
			Argv: []string{testExecCat},
		},
	)
	s.Require().NoError(err)
	err = runTunnelExecSession(s.T().Context(), session, ExecRequest{}, command)
	s.Require().Error(err)
	s.NotContains(err.Error(), "remote-only-canary-14928")
	s.NotContains(err.Error(), command)
}

func execTestSSHSession(t *testing.T, finish func(ssh.Channel)) *ssh.Session {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		serveExecTestSSHConn(conn, cfg, finish)
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "test",
		HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("SSH fixture failed to stop")
		}
	})
	session, err := client.NewSession()
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func (s *tunnelExecSuite) TestAlreadyCanceledSessionDoesNotDispatchCommand() {
	var dispatched atomic.Bool
	session := execTestSSHSession(s.T(), func(ssh.Channel) { dispatched.Store(true) })
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	err := runTunnelExecSession(ctx, session, ExecRequest{}, "must-not-run")
	s.ErrorIs(err, context.Canceled)
	s.False(dispatched.Load())
}

func serveExecTestSSHConn(conn net.Conn, cfg *ssh.ServerConfig, finish func(ssh.Channel)) {
	server, channels, requests, serverErr := ssh.NewServerConn(conn, cfg)
	if serverErr != nil {
		return
	}
	defer func() { _ = server.Close() }()
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		channel, requests, channelErr := incoming.Accept()
		if channelErr != nil {
			return
		}
		for request := range requests {
			if request.Type != "exec" {
				_ = request.Reply(false, nil)
				continue
			}
			_ = request.Reply(true, nil)
			finish(channel)
			_ = channel.Close()
			break
		}
	}
}

func TestFindRunningContainerOnBoundHarvesterMachine(t *testing.T) {
	if runtime.GOOS == execTestWindowsOS {
		t.Skip("uses a POSIX Docker CLI fixture")
	}
	isolateByUIDHome(t)

	const providerName = "harvester"
	ws := &provider.Workspace{
		ID:       "harvester-workspace",
		UID:      "harvester-123456",
		Context:  config.DefaultContext,
		Provider: provider.WorkspaceProviderConfig{Name: providerName},
		Machine:  provider.WorkspaceMachineConfig{ID: "fixture-machine"},
	}
	pc := &provider.ProviderConfig{Name: providerName}
	pc.Agent.Driver = provider.DockerDriver
	pc.Agent.Docker.Path = customExecDockerCLI(t)
	pc.Exec.Create = []string{"exit 1"}
	pc.Exec.Delete = pc.Exec.Create
	pc.Exec.Status = []string{`[ "$MACHINE_ID" = fixture-machine ] && printf 'Running\n'`}
	pc.Exec.Command = []string{`
		[ "$MACHINE_ID" = fixture-machine ] || exit 1
		case "$COMMAND" in
			*"workspace status --workspace-info "*) printf 'Running\n' ;;
			*) exit 1 ;;
		esac
	`}
	require.NoError(t, provider.SaveProviderConfig(ws.Context, pc))
	require.NoError(t, provider.SaveMachineConfig(&provider.Machine{
		ID:       ws.Machine.ID,
		Context:  ws.Context,
		Provider: provider.MachineProviderConfig{Name: providerName},
	}))
	saveWorkspace(t, ws)
	container := runningContainer(fixtureContainerID, ws.UID, "fixture")
	require.NoError(t, provider.SaveWorkspaceResult(ws, &devcconfig.Result{
		ContainerDetails: container,
	}))

	cfg, err := config.LoadConfig(ws.Context, providerName)
	require.NoError(t, err)
	workspaceClient, err := Get(t.Context(), GetOptions{
		DevsyConfig: cfg,
		Args:        []string{ws.ID},
		LocalOnly:   true,
	})
	require.NoError(t, err)
	runtime, err := NewWorkspaceRuntime(cfg, workspaceClient, "")
	require.NoError(t, err)

	found, err := runtime.FindRunning(t.Context(), ws.UID, nil)
	require.NoError(t, err)
	require.Equal(t, fixtureContainerID, found.ID)
}

const containerTunnelAgentEnv = "DEVSY_TEST_CONTAINER_TUNNEL_AGENT"

const containerTunnelRecord = "container-tunnel"

type boundAgentClient struct {
	*tunnelWorkspaceClient
	agentPath string
}

func (c *boundAgentClient) AgentLocal() bool  { return true }
func (c *boundAgentClient) AgentPath() string { return c.agentPath }
func (c *boundAgentClient) AgentURL() string  { return "" }
func (c *boundAgentClient) Provider() string  { return "bound-fixture" }

func serveContainerTunnelAgent(recordDir string) int {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return 1
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return 1
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	conn := stdio.NewStdioStream(os.Stdin, os.Stdout)
	server, channels, requests, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return 1
	}
	defer func() { _ = server.Close() }()
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		channel, channelRequests, acceptErr := incoming.Accept()
		if acceptErr != nil {
			return 1
		}
		go answerContainerTunnel(recordDir, channel, channelRequests)
	}
	return 0
}

func answerContainerTunnel(
	recordDir string,
	channel ssh.Channel,
	requests <-chan *ssh.Request,
) {
	defer func() { _ = channel.Close() }()
	for request := range requests {
		if request.Type != "exec" {
			_ = request.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		_ = ssh.Unmarshal(request.Payload, &payload)
		_ = request.Reply(true, nil)
		record := filepath.Join(filepath.Clean(recordDir), containerTunnelRecord)
		// #nosec G703 -- recordDir is the parent test's TempDir
		_ = os.WriteFile(record, []byte(payload.Command), 0o600)
		if strings.Contains(payload.Command, "--"+names.RequireExisting) {
			_, _ = fmt.Fprintf(channel.Stderr(),
				"%v: the workspace container does not exist\n",
				devcontainer.ErrRequireExistingViolated,
			)
		}
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
		return
	}
}

func (s *tunnelExecSuite) TestBoundDockerExecRequiresExistingUnlessLocalIsFalse() {
	if runtime.GOOS == execTestWindowsOS {
		s.T().Skip("re-executes the test binary as a POSIX host agent")
	}
	executable, err := os.Executable()
	s.Require().NoError(err)
	for _, tc := range []struct {
		name            string
		local           types.StrBool
		requireExisting bool
	}{
		{name: "agent.local unset", local: "", requireExisting: true},
		{name: "agent.local false", local: types.StrBool(config.BoolFalse)},
	} {
		s.Run(tc.name, func() {
			recordDir := s.T().TempDir()
			s.T().Setenv(containerTunnelAgentEnv, recordDir)
			c := &boundAgentClient{
				tunnelWorkspaceClient: &tunnelWorkspaceClient{
					workspace: &provider.Workspace{ID: "bound-exec"},
					info: provider.ProviderAgentConfig{
						Driver: provider.DockerDriver,
						Local:  tc.local,
					},
					machine: &provider.Machine{ID: "bound-machine"},
				},
				agentPath: executable,
			}
			resolved, err := NewWorkspaceRuntime(&config.Config{}, c, "")
			s.Require().NoError(err)
			s.Require().IsType(&tunnelRuntime{}, resolved)

			code, _ := resolved.Exec(s.T().Context(), ExecRequest{Argv: []string{testExecCat}})
			s.NotZero(code)
			command, err := os.ReadFile(
				filepath.Clean(filepath.Join(recordDir, containerTunnelRecord)),
			)
			s.Require().NoError(err)
			s.Contains(string(command), "internal agent container-tunnel")
			if tc.requireExisting {
				s.Contains(string(command), "--"+names.RequireExisting)
				return
			}
			s.NotContains(string(command), "--"+names.RequireExisting)
		})
	}
}
