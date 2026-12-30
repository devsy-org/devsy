package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/suite"
)

type MoveSuite struct {
	suite.Suite
}

func TestMoveSuite(t *testing.T) {
	suite.Run(t, new(MoveSuite))
}

func (s *MoveSuite) TestRejectsUndoWithResume() {
	s.T().Setenv("DEVSY_HOME", s.T().TempDir())
	config.ResetPathManager()
	s.T().Cleanup(config.ResetPathManager)
	cmd := NewMoveCmd(&flags.GlobalFlags{})
	cmd.SetArgs([]string{"project", "--undo", "--resume"})

	s.ErrorContains(cmd.ExecuteContext(s.T().Context()), "flags in the group [undo resume]")
}

func (s *MoveSuite) TestRejectsUndoWithFinish() {
	s.T().Setenv("DEVSY_HOME", s.T().TempDir())
	config.ResetPathManager()
	s.T().Cleanup(config.ResetPathManager)
	cmd := NewMoveCmd(&flags.GlobalFlags{})
	cmd.SetArgs([]string{"project", "--undo", "--finish"})

	s.ErrorContains(cmd.ExecuteContext(s.T().Context()), "flags in the group [undo finish]")
}

func (s *MoveSuite) TestUserProcessesLeavesOutTheContainersOwn() {
	processes := []string{
		"101   /bin/sh -c echo Container started",
		"120   /opt/devsy/devsy internal agent container daemon",
		"131   sleep infinity",
		"140   node server.js",
		"152   claude --resume",
	}
	s.Equal([]string{"node server.js", "claude --resume"}, userProcesses(processes))
}

func (s *MoveSuite) TestOnlyTheExecutableMakesAProcessDevsys() {
	processes := []string{
		"1 sh -c '/usr/local/bin/devsy' internal agent container daemon",
		"2 su root -c /usr/local/bin/devsy helper ssh-server",
		"3 sudo -E -u dev devsy internal agent container daemon",
		"4 node server.js /workspaces/devsy internal",
		"5 sh -c cat /usr/local/bin/devsy internal",
	}
	s.Equal([]string{
		"node server.js /workspaces/devsy internal",
		"sh -c cat /usr/local/bin/devsy internal",
	}, userProcesses(processes))
}

func (s *MoveSuite) TestRefusesRunningProgramsUnlessAsked() {
	journal := &workspacemove.Journal{Containers: []workspacemove.ContainerPlan{{
		Name:      "devsy-x",
		Labels:    map[string]string{config.DevcontainerIDLabel: "x"},
		Processes: []string{"1 /sbin/docker-init -- sleep infinity", "9 npm run dev"},
	}}}
	err := (&moveJob{cmd: &MoveCmd{}, workspace: &provider.Workspace{}}).refuseUnsafe(journal)
	s.Require().ErrorContains(err, "npm run dev")
	s.Require().ErrorContains(err, "--stop-running")
	s.NoError((&moveJob{cmd: &MoveCmd{StopRunning: true}}).refuseUnsafe(journal))
}

func (s *MoveSuite) TestComposeServicesDoNotCountAsRunningPrograms() {
	journal := &workspacemove.Journal{Containers: []workspacemove.ContainerPlan{{
		Name:      "shop-db-1",
		Labels:    map[string]string{composeLabel: "shop"},
		Processes: []string{"9 postgres"},
	}}}
	s.Require().
		NoError((&moveJob{cmd: &MoveCmd{}, workspace: &provider.Workspace{}}).refuseUnsafe(journal))
	s.Equal("shop", composeProject(journal))
}

func (s *MoveSuite) TestNamesTheAgentThatIsWorking() {
	journal := &workspacemove.Journal{Containers: []workspacemove.ContainerPlan{{
		Name:   "devsy-x",
		Labels: map[string]string{config.DevcontainerIDLabel: "x"},
		Processes: []string{
			"1 /sbin/docker-init -- sleep infinity",
			"40 /usr/local/bin/devsy internal agent-task supervise fix-login",
			"41 sh -c claude -p",
		},
	}}}
	job := &moveJob{cmd: &MoveCmd{}, workspace: &provider.Workspace{ID: "shop"}}
	err := job.refuseUnsafe(journal)
	s.Require().ErrorContains(err, "an agent is working in shop (task fix-login)")
	s.Require().ErrorContains(err, "devsy agent resume shop")
	job.cmd.StopRunning = true
	s.NoError(job.refuseUnsafe(journal))
}

func (s *MoveSuite) TestMapsTheProjectFolderOnlyWhenItDiffers() {
	s.Nil(pathMap("/home/a/shop", "/home/a/shop"))
	s.Equal(map[string]string{"/a": "/b"}, pathMap("/a", "/b"))
}
