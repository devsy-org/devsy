package feature

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/suite"
)

type OCIFeatureTestSuite struct {
	suite.Suite
}

func TestOCIFeatureTestSuite(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping OCI pull test in short mode")
	}
	suite.Run(t, new(OCIFeatureTestSuite))
}

func (s *OCIFeatureTestSuite) TestProcessOCIFeature_HappyPath() {
	dir := s.T().TempDir()
	orig := os.Getenv("XDG_CACHE_HOME")
	s.T().Setenv("XDG_CACHE_HOME", dir)
	defer func() {
		if orig != "" {
			_ = os.Setenv("XDG_CACHE_HOME", orig)
		}
	}()

	res, err := processOCIFeature("ghcr.io/devcontainers/features/go:1", "", "")
	s.Require().NoError(err)
	s.DirExists(res.folder)
	s.FileExists(filepath.Join(res.folder, "devcontainer-feature.json"))
	s.Contains(res.resolved, "@sha256:")
	s.Contains(res.integrity, "sha256:")
}
