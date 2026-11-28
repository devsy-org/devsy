//go:build !windows

package docker

import (
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/pkg/pool/egress/sidecar"
	"github.com/devsy-org/devsy/pkg/pool/provider"
)

func (s *ProviderSuite) TestConfigPersistsBySessionAndReclaimRemovesItAfterRestart() {
	spec := egressTestSpec()
	spec.Egress.Config.AlwaysDeny = []string{"203.0.113.0/24"}
	spec.Egress.Config.SessionID = "wrong"
	spec.Egress.Config.Bind = "0.0.0.0:3128"
	spec.Egress.Config.EventsSocket = "/wrong"
	state, locks := s.configTestDirs()
	p := New(s.d, WithStateDir(state), WithLockDir(locks))
	plan := testConfigPlan()
	s.Require().NoError(p.writeEgressConfig(spec, plan))
	path := filepath.Join(state, "pool-egress-test", "p-egress-test-abcdefghij", "egress.json")
	cfg, err := sidecar.Load(path)
	s.Require().NoError(err)
	s.Equal("172.29.0.2:3128", cfg.Bind)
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
	second := New(s.d, WithStateDir(state), WithLockDir(locks))
	s.Require().NoError(second.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	s.NoFileExists(path)
	s.FileExists(filepath.Join(state, "pool-"+spec.Pool, other.Session, "egress.json"))
}

func (s *ProviderSuite) TestSidecarUserMatchesPrivateConfigOwner() {
	if os.Geteuid() == 0 {
		s.T().Skip("root cannot enforce egress")
	}
	spec := egressTestSpec()
	state, _ := s.configTestDirs()
	p := New(s.d, WithStateDir(state))
	s.Require().NoError(p.writeEgressConfig(spec, testConfigPlan()))

	info, err := os.Stat(p.configPath(scope{pool: spec.Pool, session: spec.Session}))
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o600), info.Mode().Perm())
	owner, ok := info.Sys().(*syscall.Stat_t)
	s.Require().True(ok)

	args, err := p.sidecarCreateArgs(spec, "session-id")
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
	p := New(s.d, WithStateDir(state), WithLockDir(locks))
	s.spawnLike(spec.Pool, spec.Session)
	s.Require().NoError(p.writeEgressConfig(spec, testConfigPlan()))
	s.d.rmErr = errInjected
	s.Require().ErrorIs(p.Reclaim(ctx, spec.Pool, spec.Session), errInjected)
	s.FileExists(p.configPath(scope{pool: spec.Pool, session: spec.Session}))
}

func (s *ProviderSuite) TestConfigWriterValidatesBeforeCreatingState() {
	spec := egressTestSpec()
	state, _ := s.configTestDirs()
	p := New(s.d, WithStateDir(state))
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

func (s *ProviderSuite) TestConfigWriteAndReclaimRefuseUnsafeStateParents() {
	for _, name := range []string{"wrong mode", "symlink", "wrong owner"} {
		s.Run(name, func() {
			spec := egressTestSpec()
			state, locks := s.configTestDirs()
			p := New(s.d, WithStateDir(state), WithLockDir(locks))
			poolDir := filepath.Join(state, "pool-"+spec.Pool)
			message := s.makeUnsafeConfigDir(name, poolDir)
			s.ErrorContains(p.writeEgressConfig(spec, testConfigPlan()), message)
			s.ErrorContains(p.Reclaim(s.T().Context(), spec.Pool, spec.Session), message)
			s.NoDirExists(filepath.Join(poolDir, spec.Session))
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
	testRoot := s.T().TempDir()
	return filepath.Join(testRoot, "state"), filepath.Join(testRoot, "locks")
}

func testConfigPlan() egressConfigPlan {
	return egressConfigPlan{
		addr:    netip.MustParseAddr("172.29.0.2"),
		bridge:  subnet{netip.MustParsePrefix("172.28.0.0/16"), netip.MustParseAddr("172.28.0.1")},
		session: subnet{netip.MustParsePrefix("172.29.0.0/16"), netip.MustParseAddr("172.29.0.1")},
		other: []subnet{
			{netip.MustParsePrefix("172.22.0.0/16"), netip.MustParseAddr("172.22.0.1")},
		},
	}
}
