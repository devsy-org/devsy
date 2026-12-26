package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/stretchr/testify/suite"
)

type MarkerClaimSuite struct {
	suite.Suite
	params hookRunParams
	runs   string
}

func TestMarkerClaimSuite(t *testing.T) {
	suite.Run(t, new(MarkerClaimSuite))
}

func (s *MarkerClaimSuite) SetupTest() {
	if containerDataDir() == "" {
		s.T().Skip("marker directory unavailable")
	}
	s.runs = filepath.Join(s.T().TempDir(), "runs")
	s.params = testParams(s.T(), context.Background(), types.LifecycleHook{})
	s.params.name = "claimTest" + workspacelogs.NewID()
	s.params.content = "created-1"
}

func (s *MarkerClaimSuite) TestFailedHookRunsAgain() {
	s.command("exit 7")
	s.Require().Error(runHook(s.params))
	s.True(failedEarlier(s.params.name, s.params.content))
	s.Require().Error(runHook(s.params))
	s.Equal(2, s.runCount())

	s.command("true")
	s.Require().NoError(runHook(s.params))
	s.Require().NoError(runHook(s.params))
	s.Equal(3, s.runCount())
	s.False(failedEarlier(s.params.name, s.params.content))
}

func (s *MarkerClaimSuite) TestInterruptedHookRunsAgain() {
	release, claimed := s.claim()
	s.Require().True(claimed)
	release()

	s.command("true")
	s.Require().NoError(runHook(s.params))
	s.Equal(1, s.runCount())
}

func (s *MarkerClaimSuite) TestRunningHookIsWaitedForAndNotRepeated() {
	release, claimed := s.claim()
	s.Require().True(claimed)
	s.command("true")
	finished := make(chan error, 1)
	go func() { finished <- runHook(s.params) }()

	select {
	case err := <-finished:
		s.FailNow("returned while the hook was still running", "%v", err)
	case <-time.After(300 * time.Millisecond):
	}
	s.Require().NoError(finishMarker(s.params.name, s.params.content, nil))
	release()

	s.Require().NoError(<-finished)
	s.NoFileExists(s.runs)
}

func (s *MarkerClaimSuite) TestLeftoverProcessIsWaitedFor() {
	if runtime.GOOS != "linux" {
		s.T().Skip("leftover processes are tracked through /proc, which only Linux containers have")
	}
	leftover := exec.Command("sleep", "0.6")
	s.Require().NoError(leftover.Start())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = leftover.Wait()
	}()
	tracker := newProcessTracker(s.params.name, true)
	tracker.started(leftover.Process.Pid)
	defer tracker.done()

	s.command("true")
	s.Require().NoError(runHook(s.params))
	select {
	case <-exited:
	default:
		s.Fail("hook started while an earlier one was still running")
	}
}

func (s *MarkerClaimSuite) command(script string) {
	s.params.commands = []types.LifecycleHook{
		{"": {"sh", "-c", "echo x >> " + s.runs + "; " + script}},
	}
}

func (s *MarkerClaimSuite) runCount() int {
	data, err := os.ReadFile(s.runs)
	s.Require().NoError(err)
	return strings.Count(string(data), "x")
}

func (s *MarkerClaimSuite) claim() (func(), bool) {
	release, claimed, err := claimMarker(context.Background(), s.params.name, s.params.content)
	s.Require().NoError(err)
	return release, claimed
}
