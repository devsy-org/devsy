package docker

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/egress/sidecar"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/stretchr/testify/require"
)

const (
	egressTestPool    = "egress-test"
	egressTestSession = "p-egress-test-abcdefghij"
	egressTestIP      = "172.21.0.2"
)

func (s *ProviderSuite) TestSpawnRefusesEvenAValidEgressSpecWithoutDockerCalls() {
	s.useEgressIdentity(1234, 5678)
	spec := egressTestSpec()
	spec.Egress.EventsSocket = listenEgressSocket(s.T())
	spec.Egress.Config.BindNetwork = "not a CIDR"
	spec.Egress.Config.BindPort = -1
	err := s.p.Spawn(s.T().Context(), spec)
	s.Require().ErrorIs(err, provider.ErrEgressUnsupported)
	s.Equal(provider.ErrEgressUnsupported.Error(), err.Error())
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestInvalidEgressSpecsNeverCallDocker() {
	s.useEgressIdentity(1234, 5678)
	for name, tc := range egressSpecCases() {
		s.Run(name, func() {
			spec := egressTestSpec()
			tc.change(spec.Egress)
			err := s.p.Spawn(s.T().Context(), spec)
			s.ErrorIs(err, provider.ErrEgressUnsupported)
			s.ErrorContains(err, tc.message)
			s.Empty(s.d.commands())
		})
	}
}

func (s *ProviderSuite) TestEgressRejectsARegularFileOrSymlinkAsSocket() {
	if runtime.GOOS == goosWindows {
		s.T().Skip("Unix socket validation")
	}
	path := filepath.Join(s.T().TempDir(), "events.sock")
	spec := egressTestSpec()
	spec.Egress.EventsSocket = path
	s.ErrorContains(s.p.validateEgressSpec(spec), "stat egress event socket")
	s.Require().NoError(os.WriteFile(path, nil, 0o600))
	s.ErrorContains(s.p.validateEgressSpec(spec), "not a Unix socket")
	spec.Egress.EventsSocket += ".link"
	s.Require().NoError(os.Symlink(listenEgressSocket(s.T()), spec.Egress.EventsSocket))
	s.ErrorContains(s.p.validateEgressSpec(spec), "not a Unix socket")
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestEgressRejectsUnsafeStateBindPath() {
	s.p.stateDir = filepath.Join(s.T().TempDir(), "comma,here")
	spec := egressTestSpec()
	spec.Egress.EventsSocket = filepath.Join(s.T().TempDir(), "events.sock")
	s.ErrorContains(s.p.validateEgressSpec(spec), "clean absolute bind paths")
}

func (s *ProviderSuite) TestSocketBindPathRejectsDockerMountDelimitersAndDotSegments() {
	for _, path := range []string{"/a/../socket", "/a/./socket", "/a,ro/socket", "/a\"/socket", "/a\nsocket"} {
		s.False(validBindPath(filepath.VolumeName(s.T().TempDir())+path), "%q", path)
	}
}

func (s *ProviderSuite) TestEnforcedDockerArguments() {
	s.useEgressIdentity(1234, 5678)
	spec := egressTestSpec()
	spec.Egress.EventsSocket = filepath.Join(s.T().TempDir(), "events socket.sock")
	p := New(s.d, WithStateDir(filepath.Join(s.T().TempDir(), "pool state")))
	addr := netip.MustParseAddr(egressTestIP)
	network := strings.Repeat("a", 64)
	cfg := filepath.Join(p.stateDir, "pool-egress-test", spec.Session, "egress.json")
	values := strings.NewReplacer("SESSION", spec.Session, "POOL", spec.Pool, "NETWORK", network,
		"USER", "1234:5678", "CONFIG", cfg, "SOCKET", spec.Egress.EventsSocket, "IMAGE", spec.Image,
		"SIDECAR", spec.Egress.Image)
	args, err := p.sidecarCreateArgs(spec, network)
	s.Require().NoError(err)
	s.Equal(expandArgv(wantSidecarArgv, values), args)
	s.Equal(expandArgv(wantWorkspaceArgv, values), egressWorkspaceCreateArgs(spec, network, addr))
	s.Empty(s.d.commands(), "building args must not create either container")
}

func (s *ProviderSuite) TestRootCannotEnforceEgress() {
	s.useEgressIdentity(0, 5678)
	spec := egressTestSpec()

	args, err := s.p.sidecarCreateArgs(spec, "session-id")
	s.ErrorIs(err, ErrEgressRootUnsupported)
	s.Nil(args)

	err = s.p.Spawn(s.T().Context(), spec)
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.ErrorIs(err, ErrEgressRootUnsupported)
	s.ErrorContains(err, "the pool must not run as root to enforce egress")
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestEgressWithoutUnixUIDIsUnsupported() {
	s.useEgressIdentity(-1, -1)
	spec := egressTestSpec()

	args, err := s.p.sidecarCreateArgs(spec, "session-id")
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.Nil(args)

	err = s.p.Spawn(s.T().Context(), spec)
	s.Equal(provider.ErrEgressUnsupported, err)
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) useEgressIdentity(uid, gid int) {
	s.T().Helper()
	old := egressIdentity
	egressIdentity = func() (int, int) { return uid, gid }
	s.T().Cleanup(func() { egressIdentity = old })
}

func (s *ProviderSuite) TestWorkspaceDoesNotInheritCatchallProxy() {
	s.T().Setenv("ALL_PROXY", "http://never.test:9999")
	s.T().Setenv("all_proxy", "http://never.test:9999")
	spec := egressTestSpec()
	addr := netip.MustParseAddr(egressTestIP)
	env := dockerEnv(egressWorkspaceCreateArgs(spec, strings.Repeat("a", 64), addr))
	s.Require().NotNil(env)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		s.False(strings.EqualFold(key, "ALL_PROXY"))
	}
	s.Nil(dockerEnv(containerCreateArgs(spec, "ordinary")))
}

func (s *ProviderSuite) TestCheckLocalDaemonRefusesRemoteHostOrContext() {
	t := s.T()
	t.Setenv("DOCKER_HOST", "ssh://example.test")
	t.Setenv("DOCKER_CONTEXT", "")
	s.ErrorContains(s.p.checkLocalDaemon(t.Context()), "requires a local Docker daemon")
	s.Empty(s.d.commands())

	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	s.Require().NoError(s.p.checkLocalDaemon(t.Context()))
	s.Empty(s.d.commands())

	t.Setenv("DOCKER_CONTEXT", "remote")
	p := New(runnerFunc(func(args []string) (string, error) {
		s.Equal(strings.Fields(`context inspect --format`), args[:3])
		return "tcp://example.test:2376\n", nil
	}))
	s.ErrorContains(p.checkLocalDaemon(t.Context()), "requires a local Docker daemon")
}

func (s *ProviderSuite) TestInspectSessionNetworkBindsIDAndChecksLiveLabels() {
	ctx, spec := s.T().Context(), egressTestSpec()
	sc := scope{pool: spec.Pool, session: spec.Session}
	out, err := s.d.Run(ctx, networkCreateArgs(spec)...)
	s.Require().NoError(err)
	uid, err := parseID(out)
	s.Require().NoError(err)
	n, err := s.p.inspectSessionNet(ctx, uid, sc)
	s.Require().NoError(err)
	s.Equal(uid, n.ID)

	raw, err := s.d.Run(ctx, kindNetwork, verbInspect, flagFormat, "{{json .}}", "--", uid)
	s.Require().NoError(err)
	wrong := New(runnerFunc(func([]string) (string, error) {
		return strings.Replace(string(raw), uid, strings.Repeat("b", 64), 1), nil
	}))
	_, err = wrong.inspectSessionNet(ctx, uid, sc)
	s.ErrorContains(err, "identity does not match")

	s.d.relabel(uid, provider.LabelPool, "foreign")
	_, err = s.p.inspectSessionNet(ctx, uid, sc)
	s.ErrorContains(err, "pool label does not match")
}

const wantSidecarArgv = `
container create --name devsy-pool-SESSION-sidecar
--label devsy.sh/pool=POOL --label devsy.sh/pool-session=SESSION --label devsy.sh/pool-role=sidecar
--network NETWORK --network-alias egress
--read-only --cap-drop ALL --security-opt no-new-privileges --user USER
--pids-limit 64 --memory 64m --cpus 0.5 --tmpfs /tmp:rw,nosuid,nodev,noexec,size=4m
--env DEVSY_DISABLE_TELEMETRY=true --env HOME=/tmp --restart no --pull=never
--mount type=bind,source=CONFIG,target=/egress.json,readonly
--mount type=bind,source=SOCKET,target=/events.sock,readonly
--entrypoint devsy -- SIDECAR internal egress-proxy --config /egress.json`

const wantWorkspaceArgv = `
container create --name devsy-pool-SESSION-workspace
--label devsy.sh/pool=POOL --label devsy.sh/pool-session=SESSION --label devsy.sh/pool-role=workspace
--network NETWORK --pull=never --label devsy.sh/pool-egress=true
--cap-drop NET_RAW --security-opt no-new-privileges
--env HTTP_PROXY=http://172.21.0.2:3128 --env HTTPS_PROXY=http://172.21.0.2:3128
--env http_proxy=http://172.21.0.2:3128 --env https_proxy=http://172.21.0.2:3128
--env NO_PROXY=127.0.0.1,localhost,::1 --env no_proxy=127.0.0.1,localhost,::1
--env ALL_PROXY --env all_proxy -- IMAGE`

func expandArgv(template string, values *strings.Replacer) []string {
	args := strings.Fields(template)
	for i := range args {
		args[i] = values.Replace(args[i])
	}
	return args
}

func egressTestSpec() provider.Spec {
	return provider.Spec{
		Pool: egressTestPool, Session: egressTestSession, Image: testImage,
		Egress: &provider.EgressSpec{
			Image:        "local-sidecar:v1",
			EventsSocket: "relative.sock",
			Config: sidecar.Config{
				Egress:   poolconfig.Egress{Default: poolconfig.EgressDeny},
				MaxConns: 7,
			},
		},
	}
}

func listenEgressSocket(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == goosWindows {
		t.Skip("Unix socket validation")
	}
	dir, err := os.MkdirTemp("/tmp", "pool-sock-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	path := filepath.Join(dir, "events.sock")
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ln.Close()) })
	return path
}

type invalidEgressSpec struct {
	change  func(*provider.EgressSpec)
	message string
}

func egressSpecCases() map[string]invalidEgressSpec {
	return map[string]invalidEgressSpec{
		"sidecar image": {
			func(e *provider.EgressSpec) { e.Image = "-sidecar" },
			"image reference is not valid",
		},
		"policy": {
			func(e *provider.EgressSpec) { e.Config.Egress.Default = "allow" },
			"egress config egress",
		},
		"negative limit": {
			func(e *provider.EgressSpec) { e.Config.MaxConns = -1 },
			"must not be negative",
		},
		"long timeout": {
			func(e *provider.EgressSpec) { e.Config.LifetimeSeconds = 86401 },
			"timeouts must be at most",
		},
		"relative socket": {
			func(e *provider.EgressSpec) { e.EventsSocket = "relative.sock" },
			"clean absolute bind paths",
		},
	}
}
