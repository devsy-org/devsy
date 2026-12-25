//go:build !windows

package docker

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

const (
	realSidecarEnv = "DEVSY_POOL_SIDECAR_IMAGE"
	requireNative  = "DEVSY_POOL_REQUIRE_NATIVE"
)

func newRealSession(t *testing.T, pool string) string {
	t.Helper()
	id, err := session.NewID(pool)
	require.NoError(t, err)
	return id
}

func realSidecarImage(t *testing.T) string {
	t.Helper()
	image := os.Getenv(realSidecarEnv)
	switch {
	case os.Getenv(realDockerEnv) != "1":
		t.Skip("set " + realDockerEnv + "=1 to run against a Docker daemon")
	case os.Geteuid() == 0:
		require.NotEqual(
			t,
			"1",
			os.Getenv(requireNative),
			"enforcement needs a non-root pool process",
		)
		t.Skip("enforcement needs a non-root pool process")
	case image == "":
		require.NotEqual(t, "1", os.Getenv(requireNative), "set "+realSidecarEnv)
		t.Skip("set " + realSidecarEnv + " to a locally built sidecar image")
	}
	return image
}

func (h *realDocker) nativeLinux(t *testing.T) bool {
	t.Helper()
	host := h.must(t, "info", "--format", "{{.OperatingSystem}}")
	host = strings.ToLower(host)
	return runtime.GOOS == "linux" && !strings.Contains(host, "docker desktop") &&
		!strings.Contains(host, "orbstack")
}

func TestRealEgressReadinessTimeoutReclaimsContainers(t *testing.T) {
	image := realSidecarImage(t)
	h := newRealDocker(t)
	ev := newRealEventServer(t)
	p := h.egressProvider(t, ev.waitReady)
	p.readyBound = 3 * time.Second
	spec := h.egressSession(t, p, realPool(t), image)
	ln, release := realEgressSocket(t, spec)
	stop := func() { closeTestSocket(t, ln) }
	if !h.nativeLinux(t) {
		stop = ev.serve(t, ln)
		t.Log("VM daemon: waiting for a real events-socket connection must time out")
	}
	ctx := t.Context()
	require.NoError(t, p.Spawn(ctx, spec))
	h.assertStoppedSidecar(t, p, spec)
	err := p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	require.ErrorIs(t, err, provider.ErrEnforcerUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(
		t,
		err,
		"sidecar did not become ready; a native Linux Docker daemon is required",
	)
	found, err := p.List(ctx, spec.Pool)
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, kindNetwork, found[0].Kind)
	stop()
	release()
	restarted := newLocked(&onceRunner{h: h}, WithStateDir(p.stateDir), WithLockDir(p.lockDir))
	require.NoError(t, restarted.Reclaim(ctx, spec.Pool, spec.Session))
	require.NoDirExists(t, filepath.Dir(spec.Egress.EventsSocket))
	h.requireClean(t)
}

func TestRealEgressWorkspaceIgnoresClientProxyConfig(t *testing.T) {
	h := newRealDocker(t)
	dockerHost := os.Getenv("DOCKER_HOST")
	if dockerHost == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		dockerHost = h.must(
			t,
			"context",
			"inspect",
			"--format",
			`{{(index .Endpoints "docker").Host}}`,
		)
	}
	config := t.TempDir()
	raw := []byte(`{"proxies":{"default":{"httpProxy":"http://client-injected.test:9",` +
		`"httpsProxy":"http://client-injected.test:9","ftpProxy":"http://client-injected.test:9",` +
		`"allProxy":"http://client-injected.test:9","noProxy":"client-injected.test"}}}`)
	require.NoError(t, os.WriteFile(filepath.Join(config, "config.json"), raw, 0o600))
	t.Setenv("DOCKER_CONFIG", config)
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", dockerHost)
	for _, key := range sidecarProxyVars {
		t.Setenv(key, "http://host-injected.test:9")
		t.Setenv(strings.ToLower(key), "http://host-injected.test:9")
	}
	pool := realPool(t)
	spec := provider.Spec{
		Pool:    pool,
		Session: newRealSession(t, pool),
		Image:   testImage,
		Egress:  &provider.EgressSpec{},
	}
	n := realSessionNetwork(t, h, spec)
	addr := netip.MustParseAddr("172.21.0.2")
	ordinary := h.must(t, containerCreateArgs(spec, n.ID, testRootFor(spec.Pool))...)
	format := "{{range .Config.Env}}{{println .}}{{end}}"
	require.Contains(
		t,
		h.must(t, nounContainer, verbInspect, flagFormat, format, "--", ordinary),
		"client-injected.test",
	)
	h.must(t, nounContainer, "rm", "--", ordinary)
	args, err := egressWorkspaceCreateArgs(
		spec,
		workspaceNetwork{id: n.ID, addr: addr},
		testRootFor(spec.Pool),
		nil,
	)
	require.NoError(t, err)
	workspace := h.must(t, args...)
	env := h.must(t, nounContainer, verbInspect, flagFormat, format, "--", workspace)
	require.NotContains(t, env, "client-injected.test")
	require.NotContains(t, env, "host-injected.test")
	require.Contains(t, env, "HTTPS_PROXY=http://172.21.0.2:3128")
	require.Contains(t, env, "NO_PROXY=127.0.0.1,localhost,::1,egress")
}

func (h *realDocker) egressProvider(
	t *testing.T,
	wait func(context.Context, string) error,
) *Provider {
	t.Helper()
	root := shortEgressDir(t)
	p := newLocked(&onceRunner{h: h}, WithStateDir(filepath.Join(root, "s")),
		WithLockDir(filepath.Join(root, "locks")), WithEgressReadiness(wait))
	return p
}

func (h *realDocker) egressSession(t *testing.T, p *Provider, pool, image string) provider.Spec {
	t.Helper()
	spec := egressTestSpec()
	spec.Pool, spec.Session, spec.Image = pool, newRealSession(t, pool), testImage
	spec.Egress.Image = image
	h.must(t, nounImage, verbImageInspect, "--", image)
	path, err := p.EventsSocketPath(pool, spec.Session)
	require.NoError(t, err)
	spec.Egress.EventsSocket = path
	return spec
}

func realEgressSocket(t *testing.T, spec provider.Spec) (net.Listener, func()) {
	t.Helper()
	socket := spec.Egress.EventsSocket
	require.NoError(t, os.MkdirAll(filepath.Dir(socket), 0o700))
	l, err := acquireLease(filepath.Dir(socket))
	require.NoError(t, err)
	release := sync.OnceFunc(l.release)
	t.Cleanup(release)
	ln, err := channel.Listen(socket)
	require.NoError(t, err)
	t.Cleanup(func() { closeTestSocket(t, ln) })
	return ln, release
}

func closeTestSocket(t *testing.T, ln net.Listener) {
	t.Helper()
	if err := ln.Close(); err != nil {
		require.ErrorIs(t, err, net.ErrClosed)
	}
}

func (h *realDocker) assertStoppedSidecar(t *testing.T, p *Provider, spec provider.Spec) {
	t.Helper()
	ctx := t.Context()
	found, err := p.List(ctx, spec.Pool)
	require.NoError(t, err)
	i := slices.IndexFunc(found, func(r provider.Resource) bool { return r.Kind == kindSidecar })
	require.NotEqual(t, -1, i)
	sidecar := found[i].UID
	require.Equal(t, neverStarted, h.startedAt(t, sidecar))
	require.Equal(t, "2", h.must(t, nounContainer, verbInspect, flagFormat,
		"{{len .NetworkSettings.Networks}}", "--", sidecar))
	require.Equal(t, "true [ALL] [no-new-privileges] 67108864 500000000 64",
		h.must(
			t,
			nounContainer,
			verbInspect,
			flagFormat,
			"{{with .HostConfig}}{{.ReadonlyRootfs}} {{.CapDrop}} {{.SecurityOpt}} "+
				"{{.Memory}} {{.NanoCpus}} {{.PidsLimit}}{{end}}",
			"--",
			sidecar,
		))
	require.Equal(t, "true", h.must(t, nounContainer, verbInspect, flagFormat,
		`{{ne .Config.User ""}}`, "--", sidecar))
	env := h.must(t, nounContainer, verbInspect, flagFormat,
		`{{range .Config.Env}}{{println .}}{{end}}`, "--", sidecar)
	require.Contains(t, strings.Split(env, "\n"), "DEVSY_DISABLE_TELEMETRY=true")
	require.Contains(t, strings.Split(env, "\n"), "HOME=/tmp")
	config := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	h.assertSidecarMounts(t, sidecar, spec.Egress.EventsSocket, config)
}

func (h *realDocker) assertSidecarMounts(t *testing.T, sidecar, socket, config string) {
	t.Helper()
	format := "{{range .Mounts}}{{.Destination}}={{.RW}};{{end}}"
	mounts := h.must(t, nounContainer, verbInspect, flagFormat, format, "--", sidecar)
	require.ElementsMatch(t, []string{"/events.sock=false", "/egress.json=false"},
		strings.Split(strings.TrimSuffix(mounts, ";"), ";"))
	for _, path := range []string{socket, config} {
		info, err := os.Lstat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

type realEvents struct {
	server  *channel.Server
	allowed chan egress.Allow
	denied  chan egress.Denial
	audit   channel.Sink
}

func newRealEventServer(t *testing.T) *realEvents {
	t.Helper()
	rec := &realEvents{allowed: make(chan egress.Allow, 8), denied: make(chan egress.Denial, 8)}
	var err error
	rec.server, err = channel.NewServer(rec, nil)
	require.NoError(t, err)
	return rec
}

func (r *realEvents) Allowed(a egress.Allow) bool {
	r.allowed <- a
	return r.audit == nil || r.audit.Allowed(a)
}

func (r *realEvents) Denied(d egress.Denial) {
	r.denied <- d
	if r.audit != nil {
		r.audit.Denied(d)
	}
}

func (r *realEvents) serve(t *testing.T, ln net.Listener) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.server.Serve(ctx, ln) }()
	stop := sync.OnceFunc(func() {
		cancel()
		require.NoError(t, <-done)
	})
	t.Cleanup(stop)
	return stop
}

func (r *realEvents) waitReady(ctx context.Context, _ string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.server.Ready():
		return nil
	}
}
