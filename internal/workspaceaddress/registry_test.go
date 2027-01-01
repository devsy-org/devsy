package workspaceaddress

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/suite"
)

const testWorkspace = "api"

type RegistrySuite struct {
	suite.Suite
	registry Registry
}

func TestRegistrySuite(t *testing.T) { suite.Run(t, new(RegistrySuite)) }

func (s *RegistrySuite) SetupTest() {
	s.registry = Registry{dir: filepath.Join(s.T().TempDir(), "addresses")}
}

func (s *RegistrySuite) TestRegisteringTwiceKeepsOneRecord() {
	first, err := s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	second, err := s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	s.Equal(first, second)
	records, err := s.registry.List()
	s.Require().NoError(err)
	s.Equal([]Record{first}, records)
}

func (s *RegistrySuite) TestSameWorkspaceNameInAnotherContextGetsItsOwnName() {
	_, err := s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	other, err := s.registry.Register(context.Background(), "work", testWorkspace)
	s.Require().NoError(err)
	s.Equal("api-work", other.Name)
}

func (s *RegistrySuite) TestTakenAndOversizedNamesStillGetAnAddress() {
	long := strings.Repeat("a", 62)
	for _, workspace := range [][2]string{
		{config.DefaultContext, testWorkspace},
		{config.DefaultContext, "api-work"},
		{"work", testWorkspace},
		{config.DefaultContext, long},
		{"work", long},
		{"other", long + "b"},
	} {
		record, err := s.registry.Register(context.Background(), workspace[0], workspace[1])
		s.Require().NoError(err, workspace)
		s.LessOrEqual(len(record.Name), 63)
	}
	records, err := s.registry.List()
	s.Require().NoError(err)
	s.Len(records, 6)
}

func (s *RegistrySuite) TestRemoveDropsOnlyThatWorkspace() {
	_, err := s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	kept, err := s.registry.Register(context.Background(), "work", testWorkspace)
	s.Require().NoError(err)
	s.Require().NoError(s.registry.Remove(config.DefaultContext, testWorkspace))
	records, err := s.registry.List()
	s.Require().NoError(err)
	s.Equal([]Record{kept}, records)
}

func (s *RegistrySuite) TestNamesThatAreNotHostLabelsAreRefused() {
	_, err := s.registry.Register(context.Background(), config.DefaultContext, "../escape")
	s.Require().Error(err)
	_, found := s.registry.Lookup("../registry")
	s.False(found)
}

func (s *RegistrySuite) TestStateIsPrivate() {
	if runtime.GOOS == "windows" {
		s.T().Skip("POSIX permissions")
	}
	record, err := s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	for path, mode := range map[string]os.FileMode{
		s.registry.dir:                     0o700,
		s.registry.recordPath(record.Name): 0o600,
	} {
		info, err := os.Stat(path)
		s.Require().NoError(err)
		s.Equal(mode, info.Mode().Perm(), path)
	}
}
