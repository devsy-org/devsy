//go:build linux || darwin

package pool

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/daemon"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/require"
)

const (
	waitPoolName = "agents"
	waitJobKey   = "build"
)

type waitBackend struct {
	providertest.Fake
	home string
}

func (b *waitBackend) OpenEventsChannel(
	hub *channel.Hub, _, id string, sink channel.Sink,
) (*channel.Channel, error) {
	return hub.Open(id, filepath.Join(b.home, id+".sock"), sink)
}

func (b *waitBackend) start(t *testing.T, file string) func() {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	result := launchPool(ctx, t, stop, upOptions{
		goos: testLinux, file: file,
		query: &daemonQuery{endpoint: unixEndpoint, info: nativeInfo},
		run: func(ctx context.Context, cfg daemon.Config) error {
			cfg.NewBackend = func(*session.Lock, *channel.Hub) daemon.Backend { return b }
			cfg.SpawnSpec = func(session.Session) provider.Spec {
				const image = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
				return provider.Spec{Image: image, Egress: &provider.EgressSpec{Image: image}}
			}
			return daemon.Run(ctx, cfg)
		},
	})
	conn := connectUpSocket(t, filepath.Join(b.home, "pools", waitPoolName, "pool.sock"))
	require.NoError(t, conn.Close())
	return func() {
		stop()
		require.NoError(t, <-result)
	}
}

func TestPoolWaitObservesDurableResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result provider.ExecResult
		reason string
		code   int
		stored *int
	}{
		{"successful", provider.ExecResult{}, "completed", 0, new(0)},
		{"nonzero", provider.ExecResult{ExitCode: 7}, "completed", 7, new(7)},
		{"job timeout", provider.ExecResult{TimedOut: true}, "job_timeout", 124, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &waitBackend{home: shortPoolTemp(t)}
			t.Setenv("DOCKER_HOST", "")
			t.Setenv("DOCKER_CONTEXT", "")
			t.Setenv("DEVSY_HOME", b.home)
			file := writeUpConfig(t)
			stop := b.start(t, file)
			b.QueueExec(tc.result, nil)
			id := waitWhileBusy(t, b, file, tc.code)
			first := waitForStoredSession(t, id)
			require.Equal(t, tc.reason, first.EndReason)
			require.Equal(t, tc.stored, first.ExitCode)
			stop()

			stop = b.start(t, file)
			replayed := waitForStoredSession(t, id)
			require.Equal(t, first.EndReason, replayed.EndReason)
			require.Equal(t, first.ExitCode, replayed.ExitCode)
			require.Equal(t, first.EndedAt, replayed.EndedAt)
			stop()
			require.Len(t, b.ExecInputs(), 1)
			require.Empty(t, b.Snapshot())
		})
	}
}

func waitWhileBusy(t *testing.T, b *waitBackend, file string, code int) string {
	t.Helper()
	started := make(chan string, 1)
	release := make(chan struct{})
	b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			started <- call.Session
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		opts := runOptions{file: file, agent: testAgent, key: waitJobKey}
		done <- opts.run(ctx, waitPoolName, runOutput{stdout: io.Discard, stderr: io.Discard})
	}()
	select {
	case id := <-started:
		out, err := executeSessionCLI(
			t,
			waitCommandName,
			waitPoolName,
			"--request-id="+waitJobKey,
			"--timeout=100ms",
		)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Empty(t, out)
		out, err = executeSessionCLI(t, sessionStatusOp, waitPoolName, id, "--result-format=text")
		require.NoError(t, err)
		require.Contains(t, out, "State: busy")
		close(release)
		err = <-done
		if code == 0 {
			require.NoError(t, err)
		} else {
			var exit *workspace.CommandExitError
			require.ErrorAs(t, err, &exit)
			require.Equal(t, code, exit.Code)
		}
		return id
	case err := <-done:
		t.Fatalf("job ended before execution: %v", err)
	case <-ctx.Done():
		t.Fatal("job never started")
	}
	return ""
}

func waitForStoredSession(t *testing.T, id string) session.Session {
	t.Helper()
	out, err := executeSessionCLI(
		t,
		waitCommandName,
		waitPoolName,
		"--request-id="+waitJobKey,
		"--result-format=json",
	)
	require.NoError(t, err)
	var record session.Session
	require.NoError(t, json.Unmarshal([]byte(out), &record))
	require.Equal(t, id, record.ID)
	require.False(t, record.EndedAt.IsZero())
	return record
}
