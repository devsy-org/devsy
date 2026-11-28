//go:build !windows

package docker

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/suite"
)

type LockDirOwnerSuite struct{ suite.Suite }

func TestLockDirOwnerSuite(t *testing.T) { suite.Run(t, new(LockDirOwnerSuite)) }

func (s *LockDirOwnerSuite) TestDefaultDirIsPerUser() {
	s.Equal(
		filepath.Join(os.TempDir(), "devsy-pool-locks-"+strconv.Itoa(os.Geteuid())),
		New(nil).lockDir,
	)
}

func (s *LockDirOwnerSuite) TestEnsureLockDirRefusesADirectoryTheCallerDoesNotOwn() {
	dir := filepath.Join(s.T().TempDir(), "locks")
	s.Require().NoError(ensureLockDir(dir))

	callerOwns = func(os.FileInfo) bool { return false }
	s.T().Cleanup(func() { callerOwns = ownedByCaller })
	s.ErrorContains(ensureLockDir(dir), "owned by the current user")
}

func (s *LockDirOwnerSuite) TestADirectoryOwnedByAnotherUserIsRefused() {
	if os.Geteuid() == 0 {
		s.T().Skip("root owns the probe directory")
	}
	info, err := os.Lstat("/")
	s.Require().NoError(err)
	s.False(ownedByCaller(info))

	own, err := os.Lstat(s.T().TempDir())
	s.Require().NoError(err)
	s.True(ownedByCaller(own))
}
