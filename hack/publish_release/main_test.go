package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
)

const testTag = "v1.2.3-beta.1"

var errGH = errors.New("gh failed")

type publishSuite struct {
	suite.Suite
	calls    []string
	passed   string
	refs     string
	releases string
	failOn   string
}

func TestPublishSuite(t *testing.T) { suite.Run(t, new(publishSuite)) }

func (s *publishSuite) SetupTest() {
	s.calls, s.passed, s.refs, s.releases, s.failOn = nil, "1\n", "", "v1.2.2\n", ""
}

func (s *publishSuite) TestCreatesThePreReleaseAndStartsTheBuild() {
	r := s.release()
	s.Require().NoError(r.publish(context.Background()))
	s.Require().Len(s.calls, 6)
	s.Contains(s.calls[4], "release create "+testTag)
	s.Contains(s.calls[4], "--prerelease --latest=false")
	s.Contains(s.calls[5], "workflow run release.yml")
	notes, err := os.ReadFile(filepath.Join(r.tempDir, "notes.md"))
	s.Require().NoError(err)
	s.Equal("notes\n", string(notes))
}

func (s *publishSuite) TestRejectsBadInput() {
	for want, change := range map[error]func(*release){
		errTag:    func(r *release) { r.tag = "v01.2.3" },
		errCommit: func(r *release) { r.commit = "abc123" },
		errNotes:  func(r *release) { r.notes = " \n\t" },
	} {
		r := s.release()
		change(&r)
		s.Require().ErrorIs(r.publish(context.Background()), want)
		s.Empty(s.calls)
	}
}

func (s *publishSuite) TestNeedsAPassingCheckUnlessSkipped() {
	s.passed = "0\n"
	r := s.release()
	s.Require().ErrorIs(r.publish(context.Background()), errNoChecks)
	r.skipChecks = true
	s.Require().NoError(r.publish(context.Background()))
}

func (s *publishSuite) TestRefusesAnExistingTagOrRelease() {
	s.refs = "refs/tags/" + testTag + "\n"
	r := s.release()
	s.Require().ErrorIs(r.publish(context.Background()), errExists)
	s.refs, s.releases = "refs/tags/"+testTag+"0\n", testTag+"\n"
	s.Require().ErrorIs(r.publish(context.Background()), errExists)
	for _, call := range s.calls {
		s.NotContains(call, "release create")
	}
}

func (s *publishSuite) TestSaysHowToStartABuildThatDidNotStart() {
	s.failOn = "workflow run"
	r := s.release()
	err := r.publish(context.Background())
	s.Require().ErrorIs(err, errGH)
	s.Contains(err.Error(), "gh workflow run release.yml --ref "+testTag)
}

func (s *publishSuite) release() release {
	return release{
		repo:    "o/r",
		tag:     testTag,
		commit:  strings.Repeat("a", 40),
		notes:   "notes",
		tempDir: s.T().TempDir(),
		gh:      s.gh,
	}
}

func (s *publishSuite) gh(_ context.Context, args ...string) (string, error) {
	call := strings.Join(args, " ")
	s.calls = append(s.calls, call)
	switch {
	case s.failOn != "" && strings.HasPrefix(call, s.failOn):
		return "", errGH
	case strings.Contains(call, "check-runs"):
		return s.passed, nil
	case strings.Contains(call, "matching-refs"):
		return s.refs, nil
	case strings.Contains(call, "releases?per_page"):
		return s.releases, nil
	}
	return "", nil
}
