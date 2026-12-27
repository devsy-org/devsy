//go:build linux || darwin

package pool

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/daemon"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestPoolUpLeavesRunUnavailable(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	home, err := os.MkdirTemp("/tmp", "pool-cmd-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(home)) })
	t.Setenv("DEVSY_HOME", home)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	config := make(chan daemon.Config, 1)
	backend := &refusalBackend{}
	run := func(ctx context.Context, cfg daemon.Config) error {
		cfg.NewBackend = func(*session.Lock, *channel.Hub) daemon.Backend { return backend }
		config <- cfg
		return daemon.Run(ctx, cfg)
	}
	query := &daemonQuery{endpoint: unixEndpoint, info: nativeInfo}
	opts := upOptions{goos: testLinux, file: writeUpConfig(t), query: query, run: run}
	result := launchPool(ctx, t, cancel, opts)
	var cfg daemon.Config
	select {
	case cfg = <-config:
	case err := <-result:
		t.Fatalf("pool did not start: %v", err)
	}
	layout, err := session.NewLayout(cfg.Root, cfg.Pool.Metadata.Name)
	require.NoError(t, err)
	conn := connectUpSocket(t, layout.SocketPath())
	providerCalls := backend.Calls()
	auditBefore := poolAuditBytes(t, layout.AuditDir())
	const runReq = `{"v":1,"op":"run","request_id":"must-not-admit","agent":{"argv":["agent"]}}`
	closed := readUpSocket(t, conn, runReq)
	require.Equal(t, "error", closed["type"])
	require.Equal(t, "unavailable", closed["code"])
	require.Equal(t, "runs are not enabled in this build", closed["message"])
	require.ErrorContains(t, runOptions{file: opts.file, agent: testAgent}.run(
		ctx, cfg.Pool.Metadata.Name, runOutput{stdout: io.Discard, stderr: io.Discard},
	), "pool run: unavailable")
	list := readUpSocket(t, connectUpSocket(t, layout.SocketPath()), `{"v":1,"op":"list"}`)
	require.Equal(t, []any{}, list["sessions"])
	require.Equal(t, providerCalls, backend.Calls())
	require.Equal(t, auditBefore, poolAuditBytes(t, layout.AuditDir()))
	cancel()
	require.NoError(t, <-result)
}

// launchPool registers a cleanup that stops the pool and waits for it to exit.
// It runs before the caller's earlier RemoveAll, so the daemon cannot still be
// writing into the home directory when a failed assertion ends the test.
func launchPool(
	ctx context.Context, t *testing.T, cancel context.CancelFunc, opts upOptions,
) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		result <- runPool(ctx, opts)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(4 * time.Second):
			t.Error("pool did not exit before cleanup")
		}
	})
	return result
}

func connectUpSocket(t *testing.T, path string) net.Conn {
	t.Helper()
	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = (&net.Dialer{}).DialContext(t.Context(), "unix", path)
		return err == nil
	}, 4*time.Second, 5*time.Millisecond)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
	return conn
}

func readUpSocket(t *testing.T, conn net.Conn, request string) map[string]any {
	t.Helper()
	_, err := io.WriteString(conn, request+"\n")
	require.NoError(t, err)
	dec := json.NewDecoder(conn)
	var frame map[string]any
	require.NoError(t, dec.Decode(&frame))
	require.ErrorIs(t, dec.Decode(&map[string]any{}), io.EOF)
	return frame
}

func poolAuditBytes(t *testing.T, dir string) map[string]string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	contents := make(map[string]string, len(files))
	for _, file := range files {
		name := file.Name()
		if strings.HasSuffix(name, ".jsonl") {
			raw, err := root.ReadFile(name)
			require.NoError(t, err)
			contents[name] = string(raw)
		}
	}
	return contents
}
