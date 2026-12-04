//go:build !windows

package daemonsocket

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/suite"
)

type DaemonSocketSuite struct {
	suite.Suite
}

func TestDaemonSocketSuite(t *testing.T) {
	suite.Run(t, new(DaemonSocketSuite))
}

func (s *DaemonSocketSuite) TestListenUnixRejectsActiveAndReplacesStaleSocket() {
	tmpDir, err := os.MkdirTemp("/tmp", "ds-*")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	addr := filepath.Join(tmpDir, "n", "d.sock")

	ln, err := ListenUnix(addr, 0o600)
	s.Require().NoError(err)

	info, err := os.Stat(addr)
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o600), info.Mode().Perm())

	// Active listener must not be replaced.
	_, err = ListenUnix(addr, 0o600)
	s.Require().Error(err)
	s.Contains(err.Error(), "address already in use")

	s.Require().NoError(ln.Close())

	// Stale socket file is replaced with the requested mode.
	s.Require().NoError(os.WriteFile(addr, nil, 0o600))
	ln2, err := ListenUnix(addr, 0o660)
	s.Require().NoError(err)
	defer func() { _ = ln2.Close() }()

	info, err = os.Stat(addr)
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o660), info.Mode().Perm())
}
