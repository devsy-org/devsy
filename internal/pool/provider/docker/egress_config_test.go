//go:build !windows

package docker

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

func (s *ProviderSuite) TestConfigPersistsBySessionAndReclaimRemovesItAfterRestart() {
	spec := egressTestSpec()
	spec.Egress.Config.AlwaysDeny = []string{"203.0.113.0/24"}
	spec.Egress.Config.SessionID = "wrong"
	spec.Egress.Config.BindNetwork = "203.0.113.0/24"
	spec.Egress.Config.BindPort = 8080
	spec.Egress.Config.EventsSocket = "/wrong"
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	plan := testConfigPlan()
	s.Require().NoError(p.writeEgressConfig(spec, plan))
	path := filepath.Join(state, "pool-egress-test", "p-egress-test-abcdefghij", "egress.json")
	cfg, err := sidecar.Load(path)
	s.Require().NoError(err)
	s.assertConfigBind(path, spec, cfg)
	s.Equal(egressTestSession, cfg.SessionID)
	s.Equal("/events.sock", cfg.EventsSocket)
	s.Equal(7, cfg.MaxConns)
	s.ElementsMatch([]string{
		"172.28.0.0/16",
		"172.28.0.1/32",
		"172.29.0.0/16",
		"172.29.0.1/32",
		"172.22.0.0/16",
		"172.22.0.1/32",
	}, cfg.AlwaysDeny)
	s.checkConfigPermissions(path, state)

	other := spec
	other.Session = s.sessionID(spec.Pool)
	s.Require().NoError(p.writeEgressConfig(other, plan))
	second := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	s.Require().NoError(second.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	s.NoFileExists(path)
	s.NoDirExists(filepath.Dir(path))
	otherPath := filepath.Join(state, "pool-"+spec.Pool, other.Session, "egress.json")
	otherCfg, err := sidecar.Load(otherPath)
	s.Require().NoError(err)
	s.Equal(other.Session, otherCfg.SessionID)
	s.Require().NoError(second.Reclaim(s.T().Context(), other.Pool, other.Session))
	s.NoDirExists(filepath.Join(state, "pool-"+spec.Pool))
	s.DirExists(state)
}

func (s *ProviderSuite) assertConfigBind(path string, spec provider.Spec, cfg sidecar.Config) {
	s.T().Helper()
	s.Equal("172.29.0.0/16", cfg.BindNetwork)
	s.Equal(3128, cfg.BindPort)
	raw, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)
	var fields map[string]any
	s.Require().NoError(json.Unmarshal(raw, &fields))
	s.NotContains(fields, "bind")
	s.Equal("172.29.0.0/16", fields["bindNetwork"])
	s.Equal(float64(3128), fields["bindPort"])

	args, err := egressWorkspaceCreateArgs(
		spec,
		workspaceNetwork{id: egressTestNetwork, addr: netip.MustParseAddr("172.29.0.2")},
		testRoot,
		nil,
	)
	s.Require().NoError(err)
	s.Contains(args, "HTTP_PROXY=http://172.29.0.2:"+strconv.Itoa(cfg.BindPort))
}

const (
	narrowerSessionSubnet = "172.29.0.0/24"
	wantDenyOverlap       = "overlaps alwaysDeny"
)

func (s *ProviderSuite) TestInvalidBindPlansDoNotCreateState() {
	const (
		outboundNet = "bridge"
		otherNet    = "other"
		sessionNet  = "session"
	)
	cases := []struct {
		name   string
		target string
		prefix string
		want   string
	}{
		{"bridge overlap", outboundNet, narrowerSessionSubnet, "overlaps the outbound bridge"},
		{"other subnet inside bind", otherNet, narrowerSessionSubnet, wantDenyOverlap},
		{"other subnet contains bind", otherNet, "172.28.0.0/15", wantDenyOverlap},
		{"other subnet equals bind", otherNet, "172.29.0.0/16", wantDenyOverlap},
		{"other network reuses gateway", otherNet, "172.29.0.1/32", wantDenyOverlap},
		{
			"partial link-local overlap",
			sessionNet,
			"169.252.0.0/14",
			"overlaps the IPv4 link-local range",
		},
		{"IPv6 session", sessionNet, "fd00::/64", "canonical IPv4 subnet"},
		{"noncanonical session", sessionNet, "172.29.0.7/16", "canonical IPv4 subnet"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			spec, plan := egressTestSpec(), testConfigPlan()
			prefix := netip.MustParsePrefix(tc.prefix)
			network := subnet{prefix, prefix.Addr()}
			if prefix == plan.session.prefix {
				network.gateway = plan.session.gateway
			}
			switch tc.target {
			case outboundNet:
				plan.bridge = network
			case otherNet:
				plan.other = append(plan.other, network)
			case sessionNet:
				plan.session = network
			}
			state, _ := s.configTestDirs()
			p := newLocked(s.d, WithStateDir(state))
			s.ErrorContains(p.writeEgressConfig(spec, plan), tc.want)
			s.NoDirExists(state)
		})
	}
}

func (s *ProviderSuite) TestInvalidCompletedConfigDoesNotCreateState() {
	for _, tc := range invalidCompletedConfigs() {
		s.Run(tc.name, func() {
			spec, plan := egressTestSpec(), testConfigPlan()
			cfg := plan.config(spec)
			tc.change(&cfg)
			state, _ := s.configTestDirs()
			p := newLocked(s.d, WithStateDir(state))
			sc := scope{pool: spec.Pool, session: spec.Session}
			s.ErrorContains(p.persistEgressConfig(sc, cfg, plan), tc.want)
			s.NoDirExists(state)
		})
	}
}

type invalidCompletedConfig struct {
	name   string
	change func(*sidecar.Config)
	want   string
}

func invalidCompletedConfigs() []invalidCompletedConfig {
	const badPort = "bindPort is outside 1..65535"
	const missingDeny = "alwaysDeny must include the session subnet and gateway"
	return []invalidCompletedConfig{
		{
			"wrong bind subnet",
			func(c *sidecar.Config) { c.BindNetwork = narrowerSessionSubnet },
			"session network",
		},
		{"zero port", func(c *sidecar.Config) { c.BindPort = 0 }, badPort},
		{"negative port", func(c *sidecar.Config) { c.BindPort = -1 }, badPort},
		{"overflow port", func(c *sidecar.Config) { c.BindPort = 65536 }, badPort},
		{
			"wrong valid port",
			func(c *sidecar.Config) { c.BindPort = 3129 },
			"match the workspace proxy port",
		},
		{"missing own subnet", withoutDeny("172.29.0.0/16"), missingDeny},
		{"missing own gateway", withoutDeny("172.29.0.1/32"), missingDeny},
		{"extra overlapping deny", func(c *sidecar.Config) {
			c.AlwaysDeny = append(c.AlwaysDeny, "172.29.1.0/24")
		}, wantDenyOverlap},
		{"malformed deny", func(c *sidecar.Config) {
			c.AlwaysDeny = append(c.AlwaysDeny, "not-a-prefix")
		}, `alwaysDeny entry "not-a-prefix" is not a CIDR`},
	}
}

func withoutDeny(entry string) func(*sidecar.Config) {
	return func(c *sidecar.Config) {
		c.AlwaysDeny = slices.DeleteFunc(c.AlwaysDeny, func(s string) bool { return s == entry })
	}
}

func (s *ProviderSuite) TestSidecarUserMatchesPrivateConfigOwner() {
	if os.Geteuid() == 0 {
		s.T().Skip("root cannot enforce egress")
	}
	spec := egressTestSpec()
	p := newLocked(s.d, WithStateDir(filepath.Join(shortEgressDir(s.T()), "s")))
	spec.Egress.EventsSocket = openEgressSocket(s.T(), p, spec)
	s.Require().NoError(p.writeEgressConfig(spec, testConfigPlan()))

	info, err := os.Stat(p.configPath(scope{pool: spec.Pool, session: spec.Session}))
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o600), info.Mode().Perm())
	owner, ok := info.Sys().(*syscall.Stat_t)
	s.Require().True(ok)

	args, err := p.sidecarCreateArgs(spec, egressTestNetwork, testRoot)
	s.Require().NoError(err)
	i := slices.Index(args, "--user")
	s.Require().GreaterOrEqual(i, 0)
	s.Require().Less(i+1, len(args))
	uid, _, _ := strings.Cut(args[i+1], ":")
	s.Equal(strconv.FormatUint(uint64(owner.Uid), 10), uid)
}

func (s *ProviderSuite) TestReclaimKeepsTheConfigIfDockerCleanupFails() {
	ctx, spec := s.T().Context(), egressTestSpec()
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	s.spawnLike(spec.Pool, spec.Session)
	s.Require().NoError(p.writeEgressConfig(spec, testConfigPlan()))
	s.d.rmErr = errInjected
	s.Require().ErrorIs(p.Reclaim(ctx, spec.Pool, spec.Session), errInjected)
	s.FileExists(p.configPath(scope{pool: spec.Pool, session: spec.Session}))
}

func (s *ProviderSuite) TestConfigWriterValidatesBeforeCreatingState() {
	spec := egressTestSpec()
	state, _ := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state))
	spec.Session = "p-other-abcdefghij"
	s.ErrorIs(p.writeEgressConfig(spec, testConfigPlan()), provider.ErrInvalidSession)
	spec = egressTestSpec()
	spec.Egress.Config.MaxConns = -1
	s.ErrorContains(p.writeEgressConfig(spec, testConfigPlan()), "must not be negative")
	s.NoDirExists(state)
}

func (s *ProviderSuite) TestConfigWriteReplacesAnInodeAndLeavesNoTempFile() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, "egress.json")
	root, err := os.OpenRoot(dir)
	s.Require().NoError(err)
	defer func() { s.NoError(root.Close()) }()
	s.Require().NoError(writePrivateConfig(path, []byte("old")))
	before, err := root.Open("egress.json")
	s.Require().NoError(err)
	defer func() { s.NoError(before.Close()) }()
	s.Require().NoError(writePrivateConfig(path, []byte("new")))
	old, err := io.ReadAll(before)
	s.Require().NoError(err)
	s.Equal("old", string(old))
	data, err := root.ReadFile("egress.json")
	s.Require().NoError(err)
	s.Equal("new", string(data))
	files, err := os.ReadDir(dir)
	s.Require().NoError(err)
	s.Len(files, 1)
}

func (s *ProviderSuite) TestConfigPublishWriteFailureRemovesTemp() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, configName)
	s.Require().NoError(writePrivateConfig(path, []byte("old")))
	tmp, err := os.CreateTemp(dir, ".egress-*")
	s.Require().NoError(err)
	s.Require().NoError(tmp.Close())

	s.ErrorContains(
		publishPrivateConfig(tmp, path, []byte("new"), (*os.File).Sync),
		"write egress config",
	)
	s.NoFileExists(tmp.Name())
	data, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)
	s.Equal("old", string(data))
}

func (s *ProviderSuite) TestConfigPublishSyncFailureKeepsOldConfig() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, configName)
	s.Require().NoError(writePrivateConfig(path, []byte("old")))
	tmp, err := os.CreateTemp(dir, ".egress-*")
	s.Require().NoError(err)
	sync := func(*os.File) error { return errInjected }
	s.ErrorIs(publishPrivateConfig(tmp, path, []byte("new"), sync), errInjected)
	s.NoFileExists(tmp.Name())
	data, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)
	s.Equal("old", string(data))
}

func (s *ProviderSuite) TestReclaimPrunesEmptyDirectoriesWithoutConfig() {
	spec := egressTestSpec()
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	path := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
	s.Require().NoError(p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	s.NoDirExists(filepath.Dir(path))
	s.NoDirExists(filepath.Dir(filepath.Dir(path)))
	s.DirExists(state)
}

func (s *ProviderSuite) TestIsolatedConfigStillRequiresWholeSessionSubnet() {
	spec, plan := egressTestSpec(), testConfigPlan()
	plan.session.gateway = netip.Addr{}
	cfg := plan.config(spec)
	s.Contains(cfg.AlwaysDeny, plan.session.prefix.String())
	s.Require().NoError(plan.validateBind(cfg))
	withoutDeny(plan.session.prefix.String())(&cfg)
	s.ErrorContains(plan.validateBind(cfg), "must include the session subnet")
}

func (s *ProviderSuite) TestConfigPublishRenameFailureRemovesTemp() {
	dir := s.T().TempDir()
	path := filepath.Join(dir, configName)
	s.Require().NoError(os.Mkdir(path, 0o700))
	s.ErrorContains(writePrivateConfig(path, nil), "publish egress config")
	files, err := os.ReadDir(dir)
	s.Require().NoError(err)
	s.Len(files, 1)
	s.DirExists(path)
}

func (s *ProviderSuite) TestOrdinaryReclaimIgnoresUnsafeStateWithoutConfig() {
	for _, shape := range []string{"missing state", "missing pool", "existing session", "state is a file"} {
		s.Run(shape, func() {
			spec := egressTestSpec()
			state, locks := s.configTestDirs()
			p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
			switch shape {
			case "missing pool":
				s.Require().NoError(os.Mkdir(state, 0o700))
				s.chmodTestDir(state, 0o755)
			case "existing session":
				s.Require().NoError(os.MkdirAll(filepath.Dir(p.configPath(scope{
					pool: spec.Pool, session: spec.Session,
				})), 0o700))
				s.chmodTestDir(state, 0o755)
			case "state is a file":
				s.Require().NoError(os.WriteFile(state, nil, 0o600))
			}
			ctx := s.T().Context()
			s.spawnLike(spec.Pool, spec.Session)
			_, err := p.ensureBridge(ctx, spec.Pool)
			s.Require().NoError(err)
			s.Require().Equal(3, s.d.count())

			s.Require().NoError(p.Reclaim(ctx, spec.Pool, spec.Session))
			s.Zero(s.d.count())
		})
	}
}

func (s *ProviderSuite) TestEnforcedReclaimRefusesUnsafeStateWithoutConfig() {
	spec := egressTestSpec()
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	s.Require().NoError(os.Mkdir(state, 0o700))
	s.chmodTestDir(state, 0o755)
	_, n := s.spawnLike(spec.Pool, spec.Session)
	s.d.relabel(n, enforcedLabel, egressEnabled)
	s.ErrorContains(p.Reclaim(s.T().Context(), spec.Pool, spec.Session), "private directory")
	s.Zero(s.d.count())
}

func (s *ProviderSuite) TestReclaimLeavesUnrelatedConfigDirectoryFiles() {
	spec := egressTestSpec()
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	s.Require().NoError(p.writeEgressConfig(spec, testConfigPlan()))
	path := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	keep := filepath.Join(filepath.Dir(path), ".egress-not-a-config-temp")
	s.Require().NoError(os.WriteFile(keep, nil, 0o600))

	s.Require().NoError(p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	s.NoFileExists(path)
	s.FileExists(keep)
}

func (s *ProviderSuite) TestReclaimRefusesConfigSymlink() {
	spec := egressTestSpec()
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	path := p.configPath(scope{pool: spec.Pool, session: spec.Session})
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
	target := filepath.Join(s.T().TempDir(), "keep")
	s.Require().NoError(os.WriteFile(target, nil, 0o600))
	s.Require().NoError(os.Symlink(target, path))

	s.ErrorContains(p.Reclaim(s.T().Context(), spec.Pool, spec.Session), "not a regular file")
	s.FileExists(target)
	info, err := os.Lstat(path)
	s.Require().NoError(err)
	s.NotZero(info.Mode() & os.ModeSymlink)
}

func (s *ProviderSuite) TestReclaimJoinsConfigErrorWithCancellationDuringBridgeRelease() {
	spec := egressTestSpec()
	state, locks := s.configTestDirs()
	p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
	s.Require().NoError(p.writeEgressConfig(spec, testConfigPlan()))
	s.chmodTestDir(state, 0o755)
	_, n := s.spawnLike(spec.Pool, spec.Session)
	s.d.relabel(n, enforcedLabel, egressEnabled)
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	poolFilter := "label=" + provider.LabelPool + "=" + spec.Pool
	sessionFilter := "label=" + provider.LabelSession + "=" + spec.Session
	s.d.before = func(args []string) {
		if slices.Contains(args, poolFilter) && !slices.Contains(args, sessionFilter) {
			cancel()
		}
	}

	err := p.Reclaim(ctx, spec.Pool, spec.Session)
	s.ErrorIs(err, context.Canceled)
	s.ErrorContains(err, "private directory with mode 0700")
}

func (s *ProviderSuite) TestConfigWriteAndReclaimRefuseUnsafeStateParents() {
	for _, name := range []string{"wrong mode", "symlink", "wrong owner"} {
		s.Run(name, func() {
			spec := egressTestSpec()
			state, locks := s.configTestDirs()
			p := newLocked(s.d, WithStateDir(state), WithLockDir(locks))
			poolDir := filepath.Join(state, "pool-"+spec.Pool)
			message := s.makeUnsafeConfigDir(name, poolDir)
			s.ErrorContains(p.writeEgressConfig(spec, testConfigPlan()), message)
			s.NoDirExists(filepath.Join(poolDir, spec.Session))
			path := p.configPath(scope{pool: spec.Pool, session: spec.Session})
			s.Require().NoError(os.Mkdir(filepath.Dir(path), 0o700))
			s.Require().NoError(os.WriteFile(path, nil, 0o600))
			ctx := s.T().Context()
			_, n := s.spawnLike(spec.Pool, spec.Session)
			s.d.relabel(n, enforcedLabel, egressEnabled)
			_, err := p.ensureBridge(ctx, spec.Pool)
			s.Require().NoError(err)
			s.Require().Equal(3, s.d.count())

			s.ErrorContains(p.Reclaim(ctx, spec.Pool, spec.Session), message)
			s.Zero(s.d.count(), "the shared bridge must still be released")
			s.FileExists(path)
		})
	}
}

func (s *ProviderSuite) makeUnsafeConfigDir(name, path string) string {
	s.T().Helper()
	switch name {
	case "symlink":
		s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
		target := filepath.Join(s.T().TempDir(), "target")
		s.Require().NoError(os.Mkdir(target, 0o700))
		s.Require().NoError(os.Symlink(target, path))
		return "private directory with mode 0700"
	case "wrong owner":
		s.Require().NoError(os.MkdirAll(path, 0o700))
		old := callerOwns
		callerOwns = func(info os.FileInfo) bool { return info.Name() != filepath.Base(path) && old(info) }
		s.T().Cleanup(func() { callerOwns = old })
		return "owned by the current user"
	default:
		s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
		s.Require().NoError(os.Mkdir(path, 0o750))
		s.chmodTestDir(path, 0o750)
		return "private directory with mode 0700"
	}
}

func (s *ProviderSuite) checkConfigPermissions(path, state string) {
	s.T().Helper()
	for file, mode := range map[string]os.FileMode{
		path: 0o600, filepath.Dir(path): 0o700, filepath.Dir(filepath.Dir(path)): 0o700, state: 0o700,
	} {
		info, err := os.Stat(file)
		s.Require().NoError(err)
		s.Equal(mode, info.Mode().Perm(), file)
	}
}

func (s *ProviderSuite) configTestDirs() (string, string) {
	s.T().Helper()
	base := s.T().TempDir()
	return filepath.Join(base, "state"), filepath.Join(base, "locks")
}

func testConfigPlan() egressConfigPlan {
	return egressConfigPlan{
		bridge:  subnet{netip.MustParsePrefix("172.28.0.0/16"), netip.MustParseAddr("172.28.0.1")},
		session: subnet{netip.MustParsePrefix("172.29.0.0/16"), netip.MustParseAddr("172.29.0.1")},
		other: []subnet{
			{netip.MustParsePrefix("172.22.0.0/16"), netip.MustParseAddr("172.22.0.1")},
		},
	}
}
