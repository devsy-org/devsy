package main

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

const (
	scheduleEvent = "schedule"
	dispatchEvent = "workflow_dispatch"
)

type desktopSuite struct{ suite.Suite }

func TestDesktopSuite(t *testing.T) { suite.Run(t, new(desktopSuite)) }

func (s *desktopSuite) TestMacIsSkippedOnPullRequestsAndPushes() {
	for _, event := range []string{pullRequestEvent, pushEvent} {
		unit, desktop := s.runners(event)
		s.NotContains(unit, optionalRunner, event)
		s.NotContains(desktop, optionalRunner, event)
		s.NotEmpty(unit, event)
		s.Len(desktop, 2, event)
	}
}

func (s *desktopSuite) TestOtherRunsKeepMac() {
	for _, event := range []string{scheduleEvent, dispatchEvent, ""} {
		unit, desktop := s.runners(event)
		s.Contains(unit, optionalRunner, event)
		s.Contains(desktop, optionalRunner, event)
	}
}

func (s *desktopSuite) runners(event string) (unit, desktop []string) {
	m, err := LoadManifest()
	s.Require().NoError(err)
	for _, e := range unitMatrixEntries(m, selectionOptions{event: event}) {
		unit = append(unit, e.Runner)
	}
	for _, b := range desktopBuilds(m, event).Include {
		desktop = append(desktop, b.OS)
	}
	return unit, desktop
}
