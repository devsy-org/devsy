package devcontainer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/api/pkg/devsy"
	"github.com/devsy-org/devsy/pkg/agent/tunnel"
	"github.com/devsy-org/devsy/pkg/agent/tunnelserver"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/gitcredentials"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/status"
	"github.com/devsy-org/devsy/pkg/stdio"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/devsy-org/devsy/pkg/workspacelogs"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	grpcstatus "google.golang.org/grpc/status"
)

const (
	setupTestGitHost      = "github.com"
	setupTestContext      = "setup-context"
	setupTestTokenUser    = "token-user"
	setupTestPlatformUser = "platform-user"
	setupTestPlatformPass = "platform-pass"
	setupTestTokenValue   = "token-value"
	setupRPCTimeout       = 10 * time.Second
)

type setupServerOutcome struct {
	result *config.Result
	err    error
}

type setupServerHarness struct {
	client  tunnel.TunnelClient
	cancel  context.CancelFunc
	done    chan setupServerOutcome
	once    sync.Once
	outcome setupServerOutcome
}

// stop cancels the server and returns how setupServerFunc ended.
func (h *setupServerHarness) stop(t *testing.T) setupServerOutcome {
	t.Helper()
	h.once.Do(func() {
		h.cancel()
		select {
		case h.outcome = <-h.done:
		case <-time.After(5 * time.Second):
			t.Error("setup tunnel server did not stop")
		}
	})
	return h.outcome
}

func newSetupRunner() *runner {
	return &runner{workspaceConfig: &provider.AgentWorkspaceInfo{}}
}

func startSetupServer(
	t *testing.T,
	r *runner,
	secrets setupSecrets,
	logOptions []tunnelserver.Option,
) *setupServerHarness {
	t.Helper()
	toServerR, toServerW := io.Pipe()
	toClientR, toClientW := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	h := &setupServerHarness{cancel: cancel, done: make(chan setupServerOutcome, 1)}
	setupInfo := &config.Result{
		SubstitutionContext: &config.SubstitutionContext{},
		MergedConfig:        &config.MergedDevContainerConfig{},
	}
	serve := r.setupServerFunc(setupInfo, secrets, logOptions)
	go func() {
		result, err := serve(ctx, toClientW, toServerR)
		h.done <- setupServerOutcome{result: result, err: err}
	}()
	t.Cleanup(func() {
		h.stop(t)
		_ = toServerW.Close()
		_ = toClientR.Close()
	})
	h.client = newSetupClient(t, toClientR, toServerW)
	return h
}

// newSetupClient owns the gRPC connection so cleanup can close it and stop its
// goroutines.
func newSetupClient(t *testing.T, in io.Reader, out io.WriteCloser) tunnel.TunnelClient {
	t.Helper()
	pipe := stdio.NewStdioStream(in, out)
	conn, err := grpc.NewClient(
		"passthrough:///setup-server",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return pipe, nil
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return tunnel.NewTunnelClient(conn)
}

func setupRPCContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), setupRPCTimeout)
	t.Cleanup(cancel)
	return ctx
}

// isolateHostCredentials keeps the credential RPCs away from the developer's
// real git, docker and keychain state.
func isolateHostCredentials(t *testing.T) {
	t.Helper()
	empty := t.TempDir()
	for _, name := range []string{
		"HOME", "USERPROFILE", "DOCKER_CONFIG", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "PATH",
	} {
		t.Setenv(name, empty)
	}
	t.Setenv(pkgconfig.EnvGitHelperPort, "")
}

func TestSetupServerReceivesSecretsInTheRightSlots(t *testing.T) {
	h := startSetupServer(t, newSetupRunner(), setupSecrets{
		env:   []string{"API_KEY=abc"},
		mount: []string{"tls.key=keydata"},
	}, nil)

	resp, err := h.client.Secrets(setupRPCContext(t), &tunnel.Empty{})
	require.NoError(t, err)

	got := map[string]*tunnel.Secret{}
	for _, secret := range resp.GetSecrets() {
		got[secret.GetName()] = secret
	}
	require.Len(t, got, 2)
	require.Equal(t, "abc", got["API_KEY"].GetValue())
	require.False(t, got["API_KEY"].GetMount())
	require.Equal(t, "keydata", got["tls.key"].GetValue())
	require.True(t, got["tls.key"].GetMount())
}

type recordingReporter struct {
	mu     sync.Mutex
	events []status.Event
}

func (r *recordingReporter) Report(event status.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *recordingReporter) snapshot() []status.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]status.Event(nil), r.events...)
}

func TestSetupServerReportsStatusToTheRunnerReporter(t *testing.T) {
	reporter := &recordingReporter{}
	r := newSetupRunner()
	r.reporter = reporter
	h := startSetupServer(t, r, setupSecrets{}, nil)

	_, err := h.client.Status(setupRPCContext(t), &tunnel.StatusUpdate{
		Phase: "setup", Step: "lifecycle", State: string(status.StateStarted),
	})
	require.NoError(t, err)

	events := reporter.snapshot()
	require.Len(t, events, 1)
	require.Equal(t, status.Phase("setup"), events[0].Phase)
	require.Equal(t, "lifecycle", events[0].Step)
	require.Equal(t, status.StateStarted, events[0].State)
}

func TestSetupServerCredentialAllowFlags(t *testing.T) {
	isolateHostCredentials(t)
	for _, tc := range []struct {
		name                    string
		injectGit, injectDocker types.StrBool
		wantGitAllowed          bool
		wantDockOK              bool
	}{
		{name: "both allowed by default", wantGitAllowed: true, wantDockOK: true},
		{
			name:      "git credentials disabled",
			injectGit: types.StrBool(stringFalse), wantDockOK: true,
		},
		{
			name:         "docker credentials disabled",
			injectDocker: types.StrBool(stringFalse), wantGitAllowed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSetupRunner()
			r.workspaceConfig.Agent.InjectGitCredentials = tc.injectGit
			r.workspaceConfig.Agent.InjectDockerCredentials = tc.injectDocker
			r.workspaceConfig.CLIOptions.GitToken = &provider.GitToken{
				Host: setupTestGitHost, Username: setupTestTokenUser, Token: setupTestTokenValue,
			}
			h := startSetupServer(t, r, setupSecrets{}, nil)

			_, gitErr := requestSetupGitCredentials(t, h, setupTestGitHost)
			if tc.wantGitAllowed {
				require.NoError(t, gitErr)
			} else {
				require.ErrorContains(t, gitErr, "git credentials forbidden")
			}

			// A malformed request reaches the decoder only when the flag allows it,
			// so no registry configuration is read.
			_, dockerErr := h.client.DockerCredentials(
				setupRPCContext(t), &tunnel.Message{Message: "not json"},
			)
			if tc.wantDockOK {
				require.ErrorContains(t, dockerErr, "invalid character")
			} else {
				require.ErrorContains(t, dockerErr, "docker credentials forbidden")
			}
		})
	}
}

func requestSetupGitCredentials(
	t *testing.T,
	h *setupServerHarness,
	host string,
) (*gitcredentials.GitCredentials, error) {
	t.Helper()
	request, err := json.Marshal(map[string]string{"protocol": "https", "host": host})
	require.NoError(t, err)
	resp, err := h.client.GitCredentials(
		setupRPCContext(t), &tunnel.Message{Message: string(request)},
	)
	if err != nil {
		return nil, err
	}
	got := &gitcredentials.GitCredentials{}
	require.NoError(t, json.Unmarshal([]byte(resp.GetMessage()), got))
	return got, nil
}

func setupPlatformOptions() devsy.PlatformOptions {
	return devsy.PlatformOptions{
		Enabled: true,
		UserCredentials: devsy.PlatformWorkspaceCredentials{
			GitHttp: []devsy.PlatformGitHttpCredentials{{
				Host:     setupTestGitHost,
				User:     setupTestPlatformUser,
				Password: setupTestPlatformPass,
			}},
		},
	}
}

func TestSetupServerGitCredentialSources(t *testing.T) {
	isolateHostCredentials(t)
	for _, tc := range []struct {
		name     string
		token    *provider.GitToken
		wantUser string
		wantPass string
	}{
		{
			name:     "git token wins for its own host",
			token:    &provider.GitToken{Host: setupTestGitHost, Username: setupTestTokenUser, Token: setupTestTokenValue},
			wantUser: setupTestTokenUser,
			wantPass: setupTestTokenValue,
		},
		{
			name:     "platform credentials without a git token",
			wantUser: setupTestPlatformUser,
			wantPass: setupTestPlatformPass,
		},
		{
			name:     "git token is not offered to another host",
			token:    &provider.GitToken{Host: "example.com", Username: setupTestTokenUser, Token: setupTestTokenValue},
			wantUser: setupTestPlatformUser,
			wantPass: setupTestPlatformPass,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSetupRunner()
			r.workspaceConfig.CLIOptions.GitToken = tc.token
			r.workspaceConfig.CLIOptions.Platform = setupPlatformOptions()
			h := startSetupServer(t, r, setupSecrets{}, nil)

			got, err := requestSetupGitCredentials(t, h, setupTestGitHost)
			require.NoError(t, err)
			require.Equal(t, tc.wantUser, got.Username)
			require.Equal(t, tc.wantPass, got.Password)
		})
	}
}

func TestSetupServerKeepsTheSetupInfoAndServes(t *testing.T) {
	h := startSetupServer(t, newSetupRunner(), setupSecrets{}, nil)

	_, err := h.client.Ping(setupRPCContext(t), &tunnel.Empty{})
	require.NoError(t, err)

	// Serve may return before the context check wins, which is a clean stop.
	outcome := h.stop(t)
	if outcome.err != nil {
		require.ErrorIs(t, outcome.err, context.Canceled)
	}
	require.Nil(t, outcome.result)
}

func newSetupLogSink(t *testing.T) *workspacelogs.Sink {
	t.Helper()
	store, err := workspacelogs.Open(
		workspacelogs.Options{Root: filepath.Join(t.TempDir(), "logs")},
	)
	require.NoError(t, err)
	sink, err := workspacelogs.NewSink(workspacelogs.SinkOptions{
		Store: store,
		Spec: workspacelogs.RunSpec{
			RunID: workspacelogs.NewID(), Context: setupTestContext, Command: "up",
		},
	})
	require.NoError(t, err)
	return sink
}

func TestSetupServerWithoutLogOptionsLeavesSetupLogsUnimplemented(t *testing.T) {
	h := startSetupServer(t, newSetupRunner(), setupSecrets{}, nil)

	_, err := h.client.AppendSetupLogs(setupRPCContext(t), &tunnel.AppendSetupLogsRequest{})
	require.Equal(t, codes.Unimplemented, grpcstatus.Code(err))
}

func TestSetupServerAppliesTheSetupLogSink(t *testing.T) {
	options := []tunnelserver.Option{tunnelserver.WithSetupLogSink(newSetupLogSink(t))}
	h := startSetupServer(t, newSetupRunner(), setupSecrets{}, options)

	resp, err := h.client.AppendSetupLogs(setupRPCContext(t), &tunnel.AppendSetupLogsRequest{})
	require.NoError(t, err)
	require.Equal(t, tunnel.SetupLogResult_SETUP_LOG_RESULT_REJECTED_INVALID, resp.GetResult())
}

func TestSetupServerLogOptionsOverrideTheDefaults(t *testing.T) {
	options := []tunnelserver.Option{tunnelserver.WithSecrets([]string{"FROM_LOG=1"}, nil)}
	h := startSetupServer(t, newSetupRunner(), setupSecrets{env: []string{"DEFAULT=1"}}, options)

	resp, err := h.client.Secrets(setupRPCContext(t), &tunnel.Empty{})
	require.NoError(t, err)
	require.Len(t, resp.GetSecrets(), 1)
	require.Equal(t, "FROM_LOG", resp.GetSecrets()[0].GetName())
}

type fakeTerminalUpstream struct {
	tunnel.TunnelClient
	first chan *tunnel.LifecycleTerminalRequest
}

func (f *fakeTerminalUpstream) LifecycleTerminal(
	context.Context,
	...grpc.CallOption,
) (grpc.BidiStreamingClient[tunnel.LifecycleTerminalRequest, tunnel.LifecycleTerminalResponse], error) {
	return &fakeTerminalStream{sent: f.first}, nil
}

type fakeTerminalStream struct {
	grpc.ClientStream
	sent chan *tunnel.LifecycleTerminalRequest
}

func (s *fakeTerminalStream) Send(request *tunnel.LifecycleTerminalRequest) error {
	select {
	case s.sent <- request:
	default:
	}
	return nil
}

func (s *fakeTerminalStream) Recv() (*tunnel.LifecycleTerminalResponse, error) {
	return nil, io.EOF
}

func (s *fakeTerminalStream) CloseSend() error { return nil }

func openSetupTerminal(t *testing.T, h *setupServerHarness) error {
	t.Helper()
	stream, err := h.client.LifecycleTerminal(setupRPCContext(t))
	require.NoError(t, err)
	err = stream.Send(&tunnel.LifecycleTerminalRequest{
		Frame: &tunnel.LifecycleTerminalRequest_Open{Open: &tunnel.LifecycleTerminalOpen{
			ProtocolVersion: tunnel.LifecycleTerminalProtocolVersion,
			WorkspaceUid:    "workspace-uid",
			Context:         setupTestContext,
			Nonce:           "terminal-nonce",
		}},
	})
	// Send reports io.EOF when the server has already ended the stream; the
	// server's status is only available from Recv.
	if !errors.Is(err, io.EOF) {
		require.NoError(t, err)
		require.NoError(t, stream.CloseSend())
	}
	_, err = stream.Recv()
	return err
}

func newTerminalRunner(upstream *fakeTerminalUpstream) *runner {
	r := newSetupRunner()
	r.lifecycleTerminalClient = upstream
	r.workspaceConfig.CLIOptions.LifecycleTerminal = &provider.LifecycleTerminalRequest{
		ProtocolVersion: tunnel.LifecycleTerminalProtocolVersion,
		WorkspaceUID:    "workspace-uid",
		Context:         setupTestContext,
		Nonce:           "terminal-nonce",
	}
	return r
}

func TestSetupServerKeepsLogOptionsWhenALifecycleTerminalIsSet(t *testing.T) {
	upstream := &fakeTerminalUpstream{first: make(chan *tunnel.LifecycleTerminalRequest, 1)}
	options := []tunnelserver.Option{
		tunnelserver.WithSecrets([]string{"FROM_LOG=1"}, nil),
		tunnelserver.WithSetupLogSink(newSetupLogSink(t)),
	}
	h := startSetupServer(
		t, newTerminalRunner(upstream), setupSecrets{env: []string{"DEFAULT=1"}}, options,
	)

	secrets, err := h.client.Secrets(setupRPCContext(t), &tunnel.Empty{})
	require.NoError(t, err)
	require.Len(t, secrets.GetSecrets(), 1)
	require.Equal(t, "FROM_LOG", secrets.GetSecrets()[0].GetName())
	logs, err := h.client.AppendSetupLogs(setupRPCContext(t), &tunnel.AppendSetupLogsRequest{})
	require.NoError(t, err)
	require.Equal(t, tunnel.SetupLogResult_SETUP_LOG_RESULT_REJECTED_INVALID, logs.GetResult())
	require.ErrorIs(t, openSetupTerminal(t, h), io.EOF)
}

func TestSetupServerForwardsTheLifecycleTerminalUpstream(t *testing.T) {
	upstream := &fakeTerminalUpstream{first: make(chan *tunnel.LifecycleTerminalRequest, 1)}
	h := startSetupServer(t, newTerminalRunner(upstream), setupSecrets{}, nil)

	require.ErrorIs(t, openSetupTerminal(t, h), io.EOF)

	select {
	case first := <-upstream.first:
		require.Equal(t, "terminal-nonce", first.GetOpen().GetNonce())
	case <-time.After(setupRPCTimeout):
		t.Fatal("lifecycle terminal was not forwarded upstream")
	}
}

func TestSetupServerWithoutALifecycleTerminalRequestIsUnavailable(t *testing.T) {
	r := newSetupRunner()
	r.lifecycleTerminalClient = &fakeTerminalUpstream{
		first: make(chan *tunnel.LifecycleTerminalRequest, 1),
	}
	h := startSetupServer(t, r, setupSecrets{}, nil)

	err := openSetupTerminal(t, h)
	require.Equal(t, codes.FailedPrecondition, grpcstatus.Code(err))
}
