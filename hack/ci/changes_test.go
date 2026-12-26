package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/suite"
)

type changesSuite struct {
	suite.Suite
	detector changeDetector
}

func TestChangesSuite(t *testing.T) { suite.Run(t, new(changesSuite)) }

func (s *changesSuite) SetupSuite() {
	components, err := LoadComponents()
	s.Require().NoError(err)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	s.Require().NoError(err)
	s.detector = changeDetector{
		components: components,
		graphs:     graphLoader{runner: execRunner{}, root: root},
	}
}

func (s *changesSuite) TestImportsSelectComponents() {
	selected := s.selected(changeSet{
		event: pullRequestEvent,
		files: []string{"internal/pool/engine/x.go"},
	})

	s.True(selected["pool_docker"])
	s.True(selected[goOutput])
	s.False(selected["gh_credentials"])
	s.False(selected["agent_skill"])
}

func (s *changesSuite) TestDocumentationSelectsNothing() {
	for name, run := range s.selected(changeSet{
		event: pullRequestEvent,
		files: []string{"docs/guide.md"},
	}) {
		s.False(run, name)
	}
}

func (s *changesSuite) TestRunsEverythingWhenItCannotTell() {
	for _, set := range []changeSet{
		{event: pullRequestEvent},
		{event: pullRequestEvent, files: []string{"go.sum"}},
		{event: pushEvent},
		{event: "workflow_dispatch"},
	} {
		for name, run := range s.selected(set) {
			s.True(run, name)
		}
	}
}

func (s *changesSuite) TestRemovedPackageSelectsImportingComponents() {
	selected := s.selected(changeSet{event: pullRequestEvent, files: []string{"pkg/gone/x.go"}})

	s.True(selected["gh_credentials"])
}

func (s *changesSuite) TestLightPushSelectsNothing() {
	for name, run := range s.selected(changeSet{event: pushEvent, light: true}) {
		s.False(run, name)
	}
}

func (s *changesSuite) TestManifestRejectsUnknownFields() {
	_, err := parseComponents([]byte("components:\n  go:\n    job: [lint]\n"))

	s.Require().Error(err)
}

func (s *changesSuite) selected(set changeSet) map[string]bool {
	out := map[string]bool{}
	for _, d := range s.detector.decide(context.Background(), set) {
		out[d.name] = d.selected
	}
	return out
}
