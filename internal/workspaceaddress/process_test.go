package workspaceaddress

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/suite"
)

const (
	olderRelease = "v1.44.0"
	newerRelease = "v1.45.0"
)

type ProcessSuite struct {
	suite.Suite
	registry Registry
	record   Record
	port     int
	started  int
}

func TestProcessSuite(t *testing.T) { suite.Run(t, new(ProcessSuite)) }

func (s *ProcessSuite) SetupTest() {
	s.T().Setenv(config.EnvHome, s.T().TempDir())
	s.Require().NoError(provider.SaveWorkspaceConfig(
		&provider.Workspace{ID: testWorkspace, Context: config.DefaultContext}))
	s.registry = Registry{dir: filepath.Join(s.T().TempDir(), "addresses")}
	record, err := s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	port, err := freeLoopbackPort(context.Background())
	s.Require().NoError(err)
	s.record, s.port, s.started = record, port, 0
}

func (s *ProcessSuite) TestAnOlderRouterIsReplacedAndANewerOneKept() {
	first, err := s.ensure(olderRelease)
	s.Require().NoError(err)
	s.Equal(olderRelease, first.state.Version)
	upgraded, err := s.ensure(newerRelease)
	s.Require().NoError(err)
	s.Equal(newerRelease, upgraded.state.Version)
	kept, err := s.ensure(olderRelease)
	s.Require().NoError(err)
	s.Equal(upgraded.state.Token, kept.state.Token)
	s.Equal(2, s.started)
}

func (s *ProcessSuite) TestStateLeftByACrashedRouterIsNotReportedAsRunning() {
	stale := routerState{Port: s.port, Version: newerRelease, Token: "gone"}
	s.Require().NoError(writeJSON(s.registry.statePath(), stale))
	running, err := s.ensure(newerRelease)
	s.Require().NoError(err)
	s.NotEqual(stale.Token, running.state.Token)
}

func (s *ProcessSuite) TestATakenPortIsReportedAtOnce() {
	taken, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(s.port))
	s.Require().NoError(err)
	defer func() { _ = taken.Close() }()
	began := time.Now()
	_, err = s.ensure(newerRelease)
	s.Require().ErrorContains(err, config.ContextOptionWorkspaceAddressPort)
	s.Less(time.Since(began), routerStartBudget/2)
}

func (s *ProcessSuite) TestTheStartFailureNamesTheReasonFromTheRouterLog() {
	path := filepath.Join(s.registry.dir, routerLogName)
	for logged, want := range map[string]string{
		`{"kind":"error","message":"address already in use"}`: "port 1: address already in use\n",
		"plain failure": "port 1: plain failure\n",
	} {
		s.Require().NoError(os.WriteFile(path, []byte("earlier\n"+logged+"\n"), 0o600))
		s.Contains(s.registry.startError(1, context.Canceled).Error(), want)
	}
}

func (s *ProcessSuite) TestTheReportedFallbackIsTheOneTheRouterBound() {
	taken, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(s.record.FallbackPort))
	s.Require().NoError(err)
	defer func() { _ = taken.Close() }()
	running, err := s.ensure(newerRelease)
	s.Require().NoError(err)
	live := running.Fallbacks[s.record.Name]
	s.NotZero(live)
	s.NotEqual(s.record.FallbackPort, live)
}

func (s *ProcessSuite) TestTheRouterRetiresWithTheLastAddressAndCanStartAgain() {
	_, err := s.ensure(newerRelease)
	s.Require().NoError(err)
	s.Require().NoError(s.registry.Remove(config.DefaultContext, testWorkspace))
	s.Eventually(func() bool {
		_, running := s.registry.probeRouter(context.Background())
		return !running
	}, 5*time.Second, 50*time.Millisecond)
	_, err = s.registry.Register(context.Background(), config.DefaultContext, testWorkspace)
	s.Require().NoError(err)
	_, err = s.ensure(newerRelease)
	s.Require().NoError(err)
}

func (s *ProcessSuite) starter(release string) routerStarter {
	return func(_ context.Context, port int) (<-chan error, error) {
		s.started++
		router := NewRouter(s.registry, ConnectSSH, port)
		router.version = release
		ctx, cancel := context.WithCancel(context.Background())
		exited, stopped := make(chan error, 1), make(chan struct{})
		go func() {
			exited <- router.Run(ctx)
			close(stopped)
		}()
		s.T().Cleanup(func() {
			cancel()
			<-stopped
		})
		return exited, nil
	}
}

func (s *ProcessSuite) ensure(release string) (RunningRouter, error) {
	return s.registry.ensureRouter(context.Background(), s.port, release, s.starter(release))
}
