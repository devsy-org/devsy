package pool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/daemon"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

const (
	testLinux    = "linux"
	unixEndpoint = "unix:///var/run/docker.sock"
	nativeInfo   = `{"OSType":"linux","OperatingSystem":"Ubuntu","Name":"host"}`
)

type daemonQuery struct {
	endpoint string
	info     string
	calls    []string
}

func (q *daemonQuery) Run(_ context.Context, args ...string) ([]byte, error) {
	q.calls = append(q.calls, args[0])
	switch args[0] {
	case "context":
		return []byte(q.endpoint), nil
	case "info":
		return []byte(q.info), nil
	default:
		return nil, errors.New("unexpected Docker query")
	}
}

func TestHostSupportsEnforcement(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	for _, tc := range []struct {
		name, goos, endpoint, info string
		want                       bool
	}{
		{"native", testLinux, unixEndpoint, nativeInfo, true},
		{"macOS", "darwin", unixEndpoint, nativeInfo, false},
		{
			"Docker Desktop", testLinux, unixEndpoint,
			`{"OSType":"linux","OperatingSystem":"Docker Desktop","Name":"docker-desktop"}`, false,
		},
		{
			"OrbStack", testLinux, unixEndpoint,
			`{"OSType":"linux","OperatingSystem":"Ubuntu","Name":"orbstack"}`, false,
		},
		{"Colima", testLinux, "unix:///home/user/.colima/default/docker.sock", nativeInfo, false},
		{"Lima", testLinux, "unix:///home/user/.lima/docker/sock/docker.sock", nativeInfo, false},
		{"remote", testLinux, "ssh://example.test", nativeInfo, false},
		{
			"Windows daemon", testLinux, unixEndpoint,
			`{"OSType":"windows","OperatingSystem":"Windows","Name":"windows"}`, false,
		},
		{"unknown", testLinux, unixEndpoint, "invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := &daemonQuery{endpoint: tc.endpoint, info: tc.info}
			require.Equal(t, tc.want, hostSupportsEnforcement(t.Context(), tc.goos, query))
			if tc.goos != testLinux {
				require.Empty(t, query.calls)
			}
		})
	}
}

type refusalBackend struct{ providertest.Fake }

func (*refusalBackend) OpenEventsChannel(
	*channel.Hub, string, string, channel.Sink,
) (*channel.Channel, error) {
	return nil, errors.New("unexpected event channel")
}

func TestUpRefusalLeavesNoState(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	for _, goos := range []string{"darwin", testLinux} {
		t.Run(goos, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "devsy")
			t.Setenv("DEVSY_HOME", home)
			backend := &refusalBackend{}
			backend.SetError(providertest.MethodList, errors.New("unexpected provider call"))
			started := false
			query := &daemonQuery{endpoint: unixEndpoint, info: `{
				"OSType":"linux","OperatingSystem":"Docker Desktop","Name":"sensitive-canary"}`}
			run := func(ctx context.Context, cfg daemon.Config) error {
				started = true
				cfg.NewBackend = func(*session.Lock, *channel.Hub) daemon.Backend { return backend }
				return daemon.Run(ctx, cfg)
			}
			cmd := newUpCmd(upOptions{goos: goos, query: query, run: run})
			cmd.SetArgs([]string{"-f", writeUpConfig(t)})
			cmd.SilenceErrors = true
			err := cmd.ExecuteContext(t.Context())
			require.NoFileExists(t, home)
			require.NoDirExists(t, home)
			require.False(t, started)
			require.Empty(t, backend.Calls())
			require.EqualError(t, err, "a native Linux Docker daemon is required")
		})
	}
}

func writeUpConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pool.yaml")
	data := `apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata: {name: agents}
spec:
  source: {repo: "https://example.test/repo"}
  provider: {name: docker}
  agents:
    test: {command: ["echo"]}
`
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	return path
}

func TestShutdownWatchdogRestoresSignalsAndForcesExit(t *testing.T) {
	sig, signalArrived := context.WithCancel(t.Context())
	defer signalArrived()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	restored := make(chan struct{})
	stopped := make(chan struct{})
	exits := make(chan int, 1)
	type alarm struct {
		delay time.Duration
		fire  func()
	}
	armed := make(chan alarm, 1)
	disarm := (shutdownWatchdog{
		after: func(delay time.Duration, fire func()) func() {
			armed <- alarm{delay, fire}
			return func() { close(stopped) }
		},
		exit: func(code int) { exits <- code },
	}).arm(sig, func() { close(restored) }, cancel)
	signalArrived()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("first signal did not cancel pool context")
	}
	select {
	case <-restored:
	default:
		t.Fatal("signal defaults were not restored")
	}
	timer := <-armed
	require.Equal(t, daemon.ShutdownGrace+time.Second, timer.delay)
	timer.fire()
	require.Equal(t, 1, <-exits)
	disarm()
	select {
	case <-stopped:
	default:
		t.Fatal("watchdog was not stopped")
	}
}

func TestShutdownWatchdogDispatch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		disarm    bool
		wantExits []int
	}{
		{name: "completion wins", disarm: true},
		{name: "timeout wins", wantExits: []int{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sig, signalArrived := context.WithCancel(t.Context())
			defer signalArrived()
			dispatched := make(chan func(), 1)
			var exits []int
			disarm := (shutdownWatchdog{
				after: func(_ time.Duration, fire func()) func() {
					dispatched <- fire
					return func() {}
				},
				exit: func(code int) { exits = append(exits, code) },
			}).arm(sig, func() {}, func() {})
			signalArrived()
			select {
			case fire := <-dispatched:
				if tc.disarm {
					disarm()
				}
				fire()
				require.Equal(t, tc.wantExits, exits, "watchdog exit calls")
			case <-time.After(time.Second):
				t.Fatal("watchdog callback was not dispatched")
			}
		})
	}
}
