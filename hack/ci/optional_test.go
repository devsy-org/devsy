package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/suite"
)

const (
	optionalRunner  = "macos-latest"
	linuxPassJSON   = `{"id":5,"name":"Unit Tests (ubuntu-latest)","conclusion":"success"}`
	macNoRunnerName = "Unit Tests (macos-latest)"
	linuxUnitFail   = `{"id":12,"name":"Unit Tests (ubuntu-latest)","conclusion":"failure",` +
		`"runner_name":"r2","labels":["ubuntu-latest"]}`
)

type optionalSuite struct{ suite.Suite }

func TestOptionalSuite(t *testing.T) { suite.Run(t, new(optionalSuite)) }

func (s *optionalSuite) TestMissingRunnerDoesNotBlock() {
	for _, event := range []string{pushEvent, pullRequestEvent} {
		code, out := s.check(event, noRunnerJob+"\n"+linuxPassJSON)
		s.Equal(0, code, out)
		s.Contains(out, macNoRunnerName)
	}
}

func (s *optionalSuite) TestRealFailureStillBlocks() {
	code, out := s.check(pullRequestEvent, noRunnerJob+"\n"+linuxUnitFail)
	s.Equal(1, code, out)
}

func (s *optionalSuite) TestNightlyStaysStrict() {
	code, out := s.check("schedule", noRunnerJob)
	s.Equal(1, code, out)
}

func (s *optionalSuite) TestRecoveryLeavesOptionalJobAlone() {
	for event, rerun := range map[string]bool{pushEvent: false, "schedule": true} {
		jobs := []ghJob{{
			Name:              macNoRunnerName,
			Labels:            []string{optionalRunner},
			acquisitionFailed: true,
		}}
		markOptional(jobs, []string{optionalRunner}, event)
		set, blocker := retryableJobs(jobs, nil, false)
		s.Empty(blocker)
		s.Equal(rerun, len(set.names) > 0, event)
	}
}

func (s *optionalSuite) TestManifestMarksOnlyMacOS() {
	m, err := LoadManifest()
	s.Require().NoError(err)
	s.Equal([]string{optionalRunner}, optionalRunners(m))
}

func (s *optionalSuite) check(event, jobs string) (code int, output string) {
	needs := needsObject(entry("changes", goTrue), entry(unitTestsJob, cancelledJob))
	env := map[string]string{
		defaultNeedsEnv:      needs,
		eventEnv:             event,
		"GITHUB_RUN_ID":      "7",
		"GITHUB_RUN_ATTEMPT": "1",
		"GITHUB_REPOSITORY":  testRepo,
	}
	var stdout, stderr bytes.Buffer
	check := successCheck{
		getenv:   func(name string) string { return env[name] },
		stdout:   &stdout,
		stderr:   &stderr,
		runner:   &rerunFakeRunner{outputs: map[string]string{testJobsPath: jobs}},
		optional: []string{optionalRunner},
	}
	return check.run(nil), stdout.String()
}
