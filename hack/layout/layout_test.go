package layout

import (
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
)

const (
	repositoryRoot = "../.."
	pendingFile    = "pkg-pending.txt"
)

var publicPackages = []string{
	"pkg/client",
	"pkg/client/clientimplementation",
	"pkg/command",
	"pkg/config",
	"pkg/devcontainer/config",
	"pkg/driver",
	"pkg/encoding",
	"pkg/log",
	"pkg/provider",
	"pkg/random",
	"pkg/ssh",
	"pkg/ssh/server",
	"pkg/version",
	"pkg/workspace",
}

var pathFiles = []string{
	".github/workflows/pr-ci.yml",
	".goreleaser.yml",
	"hack/ci/suites.yaml",
	"hack/lint-clean-packages.txt",
	"mise.toml",
}

var packagePath = regexp.MustCompile(`(?:^|[\s'"=]|\./|devsy/)((?:pkg|internal)/[\w./*-]*[\w*])`)

type LayoutSuite struct {
	suite.Suite
	repository fs.FS
}

func TestLayoutSuite(t *testing.T) {
	suite.Run(t, new(LayoutSuite))
}

func (s *LayoutSuite) SetupSuite() {
	s.repository = os.DirFS(repositoryRoot)
}

func (s *LayoutSuite) TestNewPackagesGoInInternal() {
	allowed := slices.Concat(publicPackages, s.pending())
	for _, dir := range s.packagesUnder("pkg") {
		s.Containsf(allowed, dir,
			"%s: put new packages under internal/; pkg/ is only for other repositories", dir)
	}
}

func (s *LayoutSuite) TestListedPackagesExist() {
	existing := s.packagesUnder("pkg")
	for _, dir := range publicPackages {
		s.Containsf(existing, dir, "other repositories import %s, which is gone", dir)
	}
	for _, dir := range s.pending() {
		s.Containsf(existing, dir, "remove %s from %s", dir, pendingFile)
	}
}

func (s *LayoutSuite) TestConfigurationPathsExist() {
	for _, name := range pathFiles {
		content, err := fs.ReadFile(s.repository, name)
		s.Require().NoError(err)
		for _, match := range packagePath.FindAllStringSubmatch(string(content), -1) {
			s.Truef(s.exists(match[1]), "%s names %s, which does not exist", name, match[1])
		}
	}
}

func (s *LayoutSuite) exists(reference string) bool {
	reference = strings.TrimSuffix(reference, "/**")
	for _, pattern := range []string{reference, strings.TrimSuffix(reference, path.Ext(reference))} {
		if matches, err := fs.Glob(s.repository, pattern); err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

func (s *LayoutSuite) pending() []string {
	content, err := os.ReadFile(pendingFile)
	s.Require().NoError(err)
	return strings.Fields(string(content))
}

func (s *LayoutSuite) packagesUnder(root string) []string {
	var dirs []string
	err := fs.WalkDir(s.repository, root, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && path.Ext(name) == ".go" {
			dirs = append(dirs, path.Dir(name))
		}
		return err
	})
	s.Require().NoError(err)
	return slices.Compact(slices.Sorted(slices.Values(dirs)))
}
