package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/suite"
)

type MoveSuite struct {
	suite.Suite
}

func TestMoveSuite(t *testing.T) {
	suite.Run(t, new(MoveSuite))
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

func (s *MoveSuite) TestRefusesRunningProgramsUnlessAsked() {
	journal := &workspacemove.Journal{Containers: []workspacemove.ContainerPlan{{
		Name:      "devsy-x",
		Labels:    map[string]string{config.DevcontainerIDLabel: "x"},
		Processes: []string{"1 /sbin/docker-init -- sleep infinity", "9 npm run dev"},
	}}}
	err := (&MoveCmd{}).refuseUnsafe(journal)
	s.Require().ErrorContains(err, "npm run dev")
	s.Require().ErrorContains(err, "--stop-running")
	s.NoError((&MoveCmd{StopRunning: true}).refuseUnsafe(journal))
}

func (s *MoveSuite) TestComposeServicesDoNotCountAsRunningPrograms() {
	journal := &workspacemove.Journal{Containers: []workspacemove.ContainerPlan{{
		Name:      "shop-db-1",
		Labels:    map[string]string{composeLabel: "shop"},
		Processes: []string{"PID CMD", "9 postgres"},
	}}}
	s.Require().NoError((&MoveCmd{}).refuseUnsafe(journal))
	s.Equal("shop", composeProject(journal))
}
