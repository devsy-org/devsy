package kube_test

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	driver "github.com/devsy-org/devsy/internal/driver/kubernetes"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/kube"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

type countingSink struct{ denied, allowed int }

type liveSession struct {
	ctx  context.Context //nolint:containedctx // one test run
	p    *kube.Provider
	pool string
	id   string
}

func (s *countingSink) Denied(egress.Denial)      { s.denied++ }
func (s *countingSink) Allowed(egress.Allow) bool { s.allowed++; return true }

func TestLiveSession(t *testing.T) {
	config := os.Getenv("DEVSY_POOL_LIVE_KUBECONFIG")
	if config == "" {
		t.Skip("set DEVSY_POOL_LIVE_KUBECONFIG to run against a cluster")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	sink := &countingSink{}
	s := openLive(ctx, t, config, sink)
	s.start(t)
	s.checkCommands(t)
	s.checkExport(t)
	require.Eventually(t, func() bool { return sink.allowed > 0 && sink.denied > 0 },
		10*time.Second, 200*time.Millisecond, "events: %+v", sink)
}

func openLive(ctx context.Context, t *testing.T, config string, sink channel.Sink) liveSession {
	t.Helper()
	client, _, err := driver.NewClient(config, "")
	require.NoError(t, err)
	dir, err := os.MkdirTemp("", "kp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	namespace := os.Getenv("DEVSY_POOL_LIVE_NAMESPACE")
	hub := channel.NewHub(nil)
	p := kube.New(kube.Config{
		Client: client.Client(), Transport: kube.NewTransport(client, namespace),
		Namespace: namespace, StateDir: dir, Ready: hub.Wait,
	})
	id, err := session.NewID("live")
	require.NoError(t, err)
	ch, err := p.OpenEventsChannel(hub, "live", id, sink)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, p.Reclaim(context.Background(), "live", id))
		left, err := p.List(context.Background(), "live")
		require.NoError(t, err)
		require.Empty(t, left)
		require.NoError(t, ch.Close())
	})
	return liveSession{ctx: ctx, p: p, pool: "live", id: id}
}

func liveSpec(pool, id string) provider.Spec {
	return provider.Spec{
		Pool: pool, Session: id, Image: "docker.io/library/devsy-pool-job:live",
		Egress: &provider.EgressSpec{
			Image: "docker.io/library/devsy-pool-sidecar:live",
			Config: sidecar.Config{
				Version: sidecar.ConfigVersion,
				Egress: poolconfig.Egress{Default: "deny", Allow: []poolconfig.AllowRule{
					{Host: "example.com", Ports: []int{443}},
				}},
			},
		},
	}
}

func (s liveSession) start(t *testing.T) {
	t.Helper()
	spec := liveSpec(s.pool, s.id)
	started := time.Now()
	require.NoError(t, s.p.Spawn(s.ctx, spec))
	require.ErrorIs(t, s.p.Spawn(s.ctx, spec), provider.ErrExists)
	var verdict provider.PolicyVerdict
	require.NoError(t, s.p.Start(s.ctx, s.pool, s.id, provider.StartOptions{
		Policy: func(_ context.Context, v provider.PolicyVerdict) error {
			verdict = v
			return nil
		},
	}))
	t.Logf("started in %s, verdict %+v", time.Since(started), verdict)
	require.Equal(t, provider.PolicyOK, verdict.Result)
}

func (s liveSession) exec(
	t *testing.T, timeout time.Duration, argv ...string,
) provider.ExecResult {
	t.Helper()
	result, err := s.p.Exec(s.ctx, s.pool, s.id, provider.ExecRequest{
		Argv: argv, Timeout: timeout, Env: map[string]string{"GREETING": "hi"},
	})
	require.NoError(t, err)
	t.Logf("%q: exit %d %q %q", argv, result.ExitCode, result.Stdout, result.Stderr)
	return result
}

func (s liveSession) checkCommands(t *testing.T) {
	t.Helper()
	shell := func(script string) provider.ExecResult {
		return s.exec(t, 30*time.Second, "/bin/sh", "-c", script)
	}
	require.Equal(t, "hi vscode\n", string(shell(`echo $GREETING $(id -un)`).Stdout))
	require.Equal(t, 3, shell("exit 3").ExitCode)
	require.Contains(t, string(shell("curl -sS -m 8 https://example.org").Stderr), "403")
	require.NotZero(t, shell("curl -sS -m 8 --noproxy '*' https://1.1.1.1").ExitCode)
	require.True(t, s.exec(t, 2*time.Second, "sleep", "60").TimedOut)
	shell("curl -sS -m 8 -o /dev/null https://example.com; true")
}

func (s liveSession) checkExport(t *testing.T) {
	t.Helper()
	s.exec(t, 30*time.Second, "/bin/sh", "-c",
		"mkdir -p /tmp/work && echo made > /tmp/work/made.txt")
	var names []string
	workspace := provider.Workspace{Pool: s.pool, Session: s.id, Folder: "/tmp/work"}
	require.NoError(t, s.p.ExportWorkspace(s.ctx, workspace, func(r io.Reader) error {
		archive := tar.NewReader(r)
		for {
			header, err := archive.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			names = append(names, header.Name)
		}
	}))
	require.Equal(t, []string{"work/", "work/made.txt"}, names)
}
