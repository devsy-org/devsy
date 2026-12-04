package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/suite"
)

type AtomicFileSuite struct {
	suite.Suite
}

func TestAtomicFileSuite(t *testing.T) {
	suite.Run(t, new(AtomicFileSuite))
}

func (s *AtomicFileSuite) TestWriteAndOverwrite() {
	path := filepath.Join(s.T().TempDir(), "state.json")

	s.Require().NoError(Write(path, []byte("first"), 0o600))
	got, err := os.ReadFile(path) //nolint:gosec // path is inside t.TempDir
	s.Require().NoError(err)
	s.Equal("first", string(got))

	s.Require().NoError(Write(path, []byte("second"), 0o600))
	got, err = os.ReadFile(path) //nolint:gosec // path is inside t.TempDir
	s.Require().NoError(err)
	s.Equal("second", string(got))
}

func (s *AtomicFileSuite) TestWriteEnsureDirCreatesParentAndSetsPerm() {
	path := filepath.Join(s.T().TempDir(), "nested", "dir", "secret.json")

	s.Require().NoError(WriteEnsureDir(path, []byte("payload"), 0o600, 0o700))

	got, err := os.ReadFile(path) //nolint:gosec // path is inside t.TempDir
	s.Require().NoError(err)
	s.Equal("payload", string(got))

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		s.Require().NoError(err)
		s.Equal(os.FileMode(0o600), info.Mode().Perm())
	}
}
