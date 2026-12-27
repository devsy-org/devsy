package docker

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

const (
	egressTestPool     = "egress-test"
	egressTestSession  = "p-egress-test-abcdefghij"
	egressTestIP       = "172.21.0.2"
	wantCleanBindPaths = "clean absolute bind paths"
	egressTestNetwork  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func (s *ProviderSuite) TestSpawnRequiresReadinessBeforeDockerCalls() {
	spec := s.readyEgressSpec()
	spec.Egress.Config.BindNetwork = "not a CIDR"
	spec.Egress.Config.BindPort = -1
	err := s.p.Spawn(s.T().Context(), spec)
	s.Require().ErrorIs(err, provider.ErrEnforcerUnavailable)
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
	spec := s.readyEgressSpec()
	path := spec.Egress.EventsSocket
	s.Require().NoError(os.Remove(path))
	s.ErrorContains(s.p.validateEgressSpec(spec), "stat egress event socket")
	s.Require().NoError(os.WriteFile(path, nil, 0o600))
	s.ErrorContains(s.p.validateEgressSpec(spec), "not a Unix socket")
	s.Require().NoError(os.Remove(path))
	s.Require().NoError(os.Symlink(listenEgressSocket(s.T()), path))
	s.ErrorContains(s.p.validateEgressSpec(spec), "not a Unix socket")
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestEgressRejectsUnsafeStateBindPath() {
	s.p.stateDir = filepath.Join(s.T().TempDir(), "comma,here")
	spec := egressTestSpec()
	spec.Egress.EventsSocket = filepath.Join(s.T().TempDir(), "events.sock")
	s.ErrorContains(s.p.validateEgressSpec(spec), wantCleanBindPaths)
}

func (s *ProviderSuite) TestSocketBindPathRejectsDockerMountDelimitersAndDotSegments() {
	for _, path := range []string{"/a/../socket", "/a/./socket", "/a,ro/socket", "/a\"/socket", "/a\nsocket"} {
		s.False(validBindPath(filepath.VolumeName(s.T().TempDir())+path), "%q", path)
	}
}

func (s *ProviderSuite) TestEnforcedDockerArguments() {
	spec := s.readyEgressSpec()
	p := s.p
	addr := netip.MustParseAddr(egressTestIP)
	network := egressTestNetwork
	cfg := filepath.Join(p.stateDir, "pool-egress-test", spec.Session, "egress.json")
	uid, _ := p.egressIdentity()
	values := strings.NewReplacer(
		"SESSION",
		spec.Session,
		"POOL",
		spec.Pool,
		"NETWORK",
		network,
		"USER",
		strconv.Itoa(uid)+":5678",
		"CONFIG",
		cfg,
		"SOCKET",
		spec.Egress.EventsSocket,
		"IMAGE",
		spec.Image,
		"SIDECAR",
		spec.Egress.Image,
		"ROOT",
		testRoot,
	)
	args, err := p.sidecarCreateArgs(spec, network, testRoot)
	s.Require().NoError(err)
	s.Equal(expandArgv(wantSidecarArgv, values), args)
	s.assertPrivateNamespaceArgs(args)
	workspace, err := egressWorkspaceCreateArgs(
		spec,
		workspaceNetwork{id: network, addr: addr},
		testRoot,
		nil,
	)
	s.Require().NoError(err)
	s.Equal(expandArgv(wantWorkspaceArgv, values), workspace)
	s.Empty(s.d.commands(), "building args must not create either container")
}

func (s *ProviderSuite) assertPrivateNamespaceArgs(args []string) {
	s.T().Helper()
	for i, arg := range args[:slices.Index(args, "--")] {
		flag, value, assigned := strings.Cut(arg, "=")
		s.NotContains([]string{"--pid", "--uts"}, flag)
		switch flag {
		case "--ipc", "--pid", "--uts", "--userns", "--cgroupns", flagNetwork:
			if !assigned {
				value = args[i+1]
			}
			s.NotEqual("host", value)
		}
	}
}

func (s *ProviderSuite) TestEgressBuildersRejectInvalidNetworkIDs() {
	spec := s.readyEgressSpec()
	addr := netip.MustParseAddr(egressTestIP)
	const noneMode = "none"
	for _, id := range []string{"host", noneMode, "aabbcc", strings.Repeat("g", 64)} {
		sidecar, err := s.p.sidecarCreateArgs(spec, id, testRoot)
		s.ErrorContains(err, "Docker network ID")
		s.Nil(sidecar)
		workspace, err := egressWorkspaceCreateArgs(
			spec,
			workspaceNetwork{id: id, addr: addr},
			testRoot,
			nil,
		)
		s.ErrorContains(err, "Docker network ID")
		s.Nil(workspace)
	}
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestSidecarBuilderRevalidatesInputs() {
	cases := []struct {
		name   string
		change func(*Provider, *provider.Spec)
		want   string
	}{
		{
			"nil Egress",
			func(_ *Provider, spec *provider.Spec) { spec.Egress = nil },
			"egress spec is required",
		},
		{
			"image",
			func(_ *Provider, spec *provider.Spec) { spec.Egress.Image = "-image" },
			"image reference is not valid",
		},
		{
			"config path",
			func(p *Provider, _ *provider.Spec) { p.stateDir += ",bad" },
			wantCleanBindPaths,
		},
		{
			"socket path",
			func(_ *Provider, spec *provider.Spec) { spec.Egress.EventsSocket = "relative" },
			wantCleanBindPaths,
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			spec := s.readyEgressSpec()
			p := newLocked(s.d, WithStateDir(s.p.stateDir))
			p.egressIdentity = s.p.egressIdentity
			tc.change(p, &spec)
			args, err := p.sidecarCreateArgs(spec, egressTestNetwork, testRoot)
			s.ErrorContains(err, tc.want)
			s.Nil(args)
			s.Empty(s.d.commands())
		})
	}
}

func (s *ProviderSuite) TestEgressRejectsInsecureSocketParent() {
	spec := s.readyEgressSpec()
	parent := filepath.Dir(spec.Egress.EventsSocket)
	s.chmodTestDir(parent, 0o755)
	s.ErrorContains(s.p.validateEgressSpec(spec), "event socket parent")
	args, err := s.p.sidecarCreateArgs(spec, egressTestNetwork, testRoot)
	s.ErrorContains(err, "event socket parent")
	s.Nil(args)

	s.chmodTestDir(parent, 0o700)
	old := callerOwns
	callerOwns = func(info os.FileInfo) bool { return info.Name() != filepath.Base(parent) && old(info) }
	s.T().Cleanup(func() { callerOwns = old })
	s.ErrorContains(s.p.validateEgressSpec(spec), "owned by the current user")
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestEgressRejectsSocketBehindForeignSymlink() {
	spec := s.readyEgressSpec()
	alias := filepath.Join(shortEgressDir(s.T()), "alias")
	s.Require().NoError(os.Symlink(filepath.Dir(s.p.stateDir), alias))
	s.p.stateDir = filepath.Join(alias, filepath.Base(s.p.stateDir))
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	spec.Egress.EventsSocket = path
	old := linkTrusted
	linkTrusted = func(info os.FileInfo) bool { return info.Name() != filepath.Base(alias) && old(info) }
	s.T().Cleanup(func() { linkTrusted = old })
	s.ErrorContains(s.p.validateEgressSpec(spec), "symlink owned by another user")
}

func (s *ProviderSuite) TestEgressRejectsSocketOwnedByAnotherUID() {
	spec := s.readyEgressSpec()
	uid, gid := s.p.egressIdentity()
	s.useEgressIdentity(uid+1, gid)
	s.ErrorContains(s.p.validateEgressSpec(spec), "event socket must be owned by the current user")
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestSidecarDoesNotInheritProxyEnvironment() {
	proxies := []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy",
		"ALL_PROXY", "all_proxy", "FTP_PROXY", "ftp_proxy",
	}
	for _, name := range proxies {
		s.T().Setenv(name, "http://never.test:9999")
	}
	s.T().Setenv("POOL_TEST_KEEP", "kept")
	args, err := s.p.sidecarCreateArgs(s.readyEgressSpec(), egressTestNetwork, testRoot)
	s.Require().NoError(err)
	env := dockerEnv(args)
	s.Contains(env, "POOL_TEST_KEEP=kept")
	for _, name := range proxies {
		s.NotContains(env, name+"=http://never.test:9999")
	}
}

func (s *ProviderSuite) TestRootCannotEnforceEgress() {
	s.useEgressIdentity(0, 5678)
	spec := egressTestSpec()

	args, err := s.p.sidecarCreateArgs(spec, egressTestNetwork, testRoot)
	s.ErrorIs(err, ErrEgressRootUnsupported)
	s.Nil(args)

	err = s.p.Spawn(s.T().Context(), spec)
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.ErrorIs(err, ErrEgressRootUnsupported)
	s.ErrorContains(err, "the pool must not run as root to enforce egress")
	err = s.p.writeEgressConfig(spec, egressConfigPlan{})
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.ErrorIs(err, ErrEgressRootUnsupported)
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestEgressWithoutUnixUIDIsUnsupported() {
	s.useEgressIdentity(-1, -1)
	uid, _ := newLocked(s.d).egressIdentity()
	s.Equal(os.Geteuid(), uid)
	spec := egressTestSpec()

	args, err := s.p.sidecarCreateArgs(spec, egressTestNetwork, testRoot)
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.Nil(args)

	err = s.p.Spawn(s.T().Context(), spec)
	s.Equal(provider.ErrEgressUnsupported, err)
	s.Empty(s.d.commands())
}

func (s *ProviderSuite) TestConfigWriterRefusesWithoutUnixUID() {
	s.useEgressIdentity(-1, -1)
	state := filepath.Join(s.T().TempDir(), "state")
	s.p.stateDir = state

	s.ErrorIs(
		s.p.writeEgressConfig(egressTestSpec(), egressConfigPlan{}),
		provider.ErrEgressUnsupported,
	)
	s.NoDirExists(state)
}

func (s *ProviderSuite) useEgressIdentity(uid, gid int) {
	s.p.egressIdentity = func() (int, int) { return uid, gid }
}

func (s *ProviderSuite) TestWorkspaceDoesNotInheritProxyEnvironment() {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "FTP_PROXY"} {
		s.T().Setenv(name, "http://never.test:9999")
		s.T().Setenv(strings.ToLower(name), "http://never.test:9999")
	}
	spec := egressTestSpec()
	addr := netip.MustParseAddr(egressTestIP)
	args, err := egressWorkspaceCreateArgs(
		spec,
		workspaceNetwork{id: egressTestNetwork, addr: addr},
		testRoot,
		nil,
	)
	s.Require().NoError(err)
	env := dockerEnv(args)
	s.Require().NotNil(env)
	for _, entry := range env {
		s.NotContains(entry, "http://never.test:9999")
	}
	s.Nil(dockerEnv(containerCreateArgs(spec, "ordinary", testRoot)))
}

func (s *ProviderSuite) TestWorkspaceCreateArgsOverrideProxyVariants() {
	spec := egressTestSpec()
	network := workspaceNetwork{id: egressTestNetwork, addr: netip.MustParseAddr(egressTestIP)}
	imageEnv := []string{
		"Http_Proxy=http://first.test:9", "Http_Proxy=http://repeat.test:9",
		"Https_Proxy=http://image-default.test:9", "No_Proxy=example.test",
		"All_Proxy=http://image-default.test:9", "Ftp_Proxy", "http_proxy=canonical", "OTHER=value",
	}
	args, err := egressWorkspaceCreateArgs(spec, network, testRoot, imageEnv)
	s.Require().NoError(err)
	s.Equal(append(workspaceProxyEnv(network.addr),
		"Http_Proxy=http://172.21.0.2:3128", "Https_Proxy=http://172.21.0.2:3128",
		"No_Proxy=127.0.0.1,localhost,::1,egress", "All_Proxy", "Ftp_Proxy",
	), createValues(args, flagEnv))
}

func (s *ProviderSuite) TestSocketCannotBeSuppliedOutsideProviderState() {
	spec := s.readyEgressSpec()
	spec.Egress.EventsSocket = listenEgressSocket(s.T())
	s.ErrorContains(s.p.validateEgressSpec(spec), "provider session path")
}

func (s *ProviderSuite) TestEnforcedNetworkCreateArguments() {
	spec := egressTestSpec()
	s.Equal([]string{
		"network",
		"create",
		"--internal",
		"--opt",
		"com.docker.network.bridge.gateway_mode_ipv4=isolated",
		flagLabel,
		"devsy.sh/pool-egress=true",
		flagLabel,
		"devsy.sh/pool=" + spec.Pool,
		flagLabel,
		"devsy.sh/pool-session=" + spec.Session,
		flagLabel,
		"devsy.sh/pool-root=" + testRoot,
		"--",
		"devsy-pool-" + spec.Session,
	}, networkCreateArgs(spec, testRoot))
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
	p := newLocked(runnerFunc(func(args []string) (string, error) {
		s.Equal(strings.Fields(`context inspect --format`), args[:3])
		return "tcp://example.test:2376\n", nil
	}))
	s.ErrorContains(p.checkLocalDaemon(t.Context()), "requires a local Docker daemon")
}

func (s *ProviderSuite) TestInspectSessionNetworkBindsIDAndChecksLiveLabels() {
	ctx, spec := s.T().Context(), egressTestSpec()
	sc := scope{pool: spec.Pool, session: spec.Session}
	spec.Egress = nil
	out, err := s.d.Run(ctx, networkCreateArgs(spec, testRootFor(spec.Pool))...)
	s.Require().NoError(err)
	uid, err := parseID(out)
	s.Require().NoError(err)
	n, err := s.p.inspectSessionNet(ctx, uid, sc, false)
	s.Require().NoError(err)
	s.Equal(uid, n.ID)

	raw, err := s.d.Run(ctx, kindNetwork, verbInspect, flagFormat, "{{json .}}", "--", uid)
	s.Require().NoError(err)
	wrong := newLocked(runnerFunc(func([]string) (string, error) {
		return strings.Replace(string(raw), uid, strings.Repeat("b", 64), 1), nil
	}))
	_, err = wrong.inspectSessionNet(ctx, uid, sc, false)
	s.ErrorContains(err, "identity does not match")

	s.d.relabel(uid, provider.LabelPool, "foreign")
	_, err = s.p.inspectSessionNet(ctx, uid, sc, false)
	s.ErrorContains(err, "pool label does not match")
}

const wantSidecarArgv = `
container create --name devsy-pool-SESSION-sidecar
--label devsy.sh/pool=POOL --label devsy.sh/pool-session=SESSION
--label devsy.sh/pool-root=ROOT --label devsy.sh/pool-role=sidecar
--label devsy.sh/pool-egress=true
--label devsy.sh/pool-workspace-image=IMAGE
--network NETWORK --network-alias egress
--read-only --cap-drop ALL --security-opt no-new-privileges --ipc private --privileged=false --user USER
--pids-limit 64 --memory 64m --cpus 0.5 --tmpfs /tmp:rw,nosuid,nodev,noexec,size=4m
--env DEVSY_DISABLE_TELEMETRY=true --env HOME=/tmp --restart no --pull=never
--mount type=bind,source=CONFIG,target=/egress.json,readonly
--mount type=bind,source=SOCKET,target=/events.sock,readonly
--env HTTP_PROXY --env http_proxy --env HTTPS_PROXY --env https_proxy --env NO_PROXY --env no_proxy
--env ALL_PROXY --env all_proxy --env FTP_PROXY --env ftp_proxy
--entrypoint /devsy -- SIDECAR internal egress-proxy --config /egress.json`

const wantWorkspaceArgv = `
container create --name devsy-pool-SESSION-workspace
--label devsy.sh/pool=POOL --label devsy.sh/pool-session=SESSION
--label devsy.sh/pool-root=ROOT --label devsy.sh/pool-role=workspace
--network NETWORK --pull=never --label devsy.sh/pool-egress=true
--cap-drop NET_RAW --security-opt no-new-privileges --cgroupns private
--env HTTP_PROXY=http://172.21.0.2:3128 --env http_proxy=http://172.21.0.2:3128
--env HTTPS_PROXY=http://172.21.0.2:3128 --env https_proxy=http://172.21.0.2:3128
--env NO_PROXY=127.0.0.1,localhost,::1,egress --env no_proxy=127.0.0.1,localhost,::1,egress
--env ALL_PROXY --env all_proxy --env FTP_PROXY --env ftp_proxy
--memory 4294967296 --memory-swap 4294967296 --pids-limit 1024 --cpus 2 -- IMAGE`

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

func (s *ProviderSuite) chmodTestDir(dir string, mode os.FileMode) {
	s.T().Helper()
	s.Require().NoError(os.Chmod(dir, mode))
}

func (s *ProviderSuite) readyEgressSpec() provider.Spec {
	s.T().Helper()
	spec, _ := s.readyEgressChannelSpec()
	return spec
}

func (s *ProviderSuite) readyEgressChannelSpec() (provider.Spec, *channel.Channel) {
	s.T().Helper()
	spec := egressTestSpec()
	s.p.stateDir = filepath.Join(shortEgressDir(s.T()), "s")
	ch := s.openReadyTestChannel(&spec)
	return spec, ch
}

func (s *ProviderSuite) openReadyTestChannel(spec *provider.Spec) *channel.Channel {
	s.T().Helper()
	if runtime.GOOS == goosWindows {
		s.T().Skip("Unix socket validation")
	}
	ch, err := s.p.OpenEventsChannel(channel.NewHub(nil), spec.Pool, spec.Session, discardEvents{})
	s.Require().NoError(err)
	t := s.T()
	t.Cleanup(func() { require.NoError(t, ch.Close()) })
	spec.Egress.EventsSocket = ch.Socket()
	s.setSocketIdentity(ch.Socket())
	return ch
}

func (s *ProviderSuite) setSocketIdentity(path string) {
	s.T().Helper()
	uid := os.Geteuid()
	if uid == 0 {
		uid = 1234
		s.Require().NoError(os.Chown(path, uid, -1))
	}
	s.useEgressIdentity(uid, 5678)
}

type discardEvents struct{}

func (discardEvents) Denied(egress.Denial) {}

func (discardEvents) Allowed(egress.Allow) bool { return true }

func listenEgressSocket(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == goosWindows {
		t.Skip("Unix socket validation")
	}
	dir := shortEgressDir(t)
	path := filepath.Join(dir, "events socket.sock")
	listenTestSocket(t, path)
	return path
}

func shortEgressDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pool-sock-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	return dir
}

func openEgressSocket(t *testing.T, p *Provider, spec provider.Spec) string {
	t.Helper()
	path, err := p.EventsSocketPath(spec.Pool, spec.Session)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	listenTestSocket(t, path)
	return path
}

func listenTestSocket(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(path, 0o600))
	t.Cleanup(func() { require.NoError(t, ln.Close()) })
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
			wantCleanBindPaths,
		},
	}
}
