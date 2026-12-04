package main

import (
	"encoding/json"
	"strings"
)

const (
	testSecondJobsPath        = testRunPath + "/attempts/2/jobs?per_page=100"
	testAcquisitionAnnotation = `{"annotation_level":"failure",` +
		`"message":"The job was not acquired by Runner of type hosted even after multiple attempts"}`
	testSupersededAnnotation = `{"annotation_level":"failure",` +
		`"message":"Canceling since a higher priority waiting request for Pull Request-pr-feat exists"}`
)

type acquisitionCase struct {
	name        string
	edit        func(*ghJob)
	annotations string
	retry       bool
}

func acquisitionCases() []acquisitionCase {
	return []acquisitionCase{
		{name: "acquisition", retry: true},
		{
			name:  "acquisition with failure conclusion",
			edit:  func(j *ghJob) { j.Conclusion = failureState },
			retry: true,
		},
		{name: "superseded", annotations: `[[` + testSupersededAnnotation + `]]`},
		{
			name:        "supersession takes precedence across pages",
			annotations: `[[` + testAcquisitionAnnotation + `],[` + testSupersededAnnotation + `]]`,
		},
		{
			name: "notice is not an acquisition failure",
			annotations: strings.Replace(
				`[[`+testAcquisitionAnnotation+`]]`,
				`"failure"`,
				`"notice"`,
				1,
			),
		},
		{name: "missing annotation", annotations: `[[]]`},
		{name: "unreadable annotation", annotations: `{"message":"Server Error"}`},
		{name: "runner assigned", edit: func(j *ghJob) { j.RunnerID = 123 }},
		{name: "steps ran", edit: func(j *ghJob) { j.Steps = []ghStep{{Name: "Set up job"}} }},
		{
			name: "test failure",
			edit: func(j *ghJob) {
				j.Conclusion = failureState
				j.RunnerName = "runner"
				j.Steps = []ghStep{{Name: "run unit tests"}}
			},
		},
	}
}

func (s *rerunSuite) TestAcquisitionClassification() {
	base := job(macUnitTests, cancelledState, "", "macos-latest")
	base.ID = 21
	for _, tt := range acquisitionCases() {
		s.Run(tt.name, func() {
			j := base
			if tt.edit != nil {
				tt.edit(&j)
			}
			data, err := json.Marshal(j)
			s.Require().NoError(err)
			fake := &rerunFakeRunner{outputs: map[string]string{
				testRunPath:  failedRun,
				testJobsPath: string(data) + "\n" + aggregatorJob,
			}}
			if tt.annotations != "" {
				fake.outputs[testAnnotationPath] = tt.annotations
			}

			out, err := s.runRerun(fake, "--ignore", aggregator, "--attempt", "1")

			s.Require().NoError(err)
			s.Equal(tt.retry, postedFailedJobs(fake), out)
		})
	}
}

type retryWindowCase struct {
	name    string
	run     string
	attempt string
	head    string
	jobs    string
	retry   bool
}

func retryWindowCases() []retryWindowCase {
	secondAttempt := strings.Replace(failedRun, `"run_attempt":1`, `"run_attempt":2`, 1)
	return []retryWindowCase{
		{
			name:    "second acquisition retry",
			run:     secondAttempt,
			attempt: "2",
			jobs:    noRunnerJob,
			retry:   true,
		},
		{name: "stale event", run: secondAttempt, attempt: "1", jobs: noRunnerJob},
		{
			name:    "prior retry on another run counts",
			run:     secondAttempt,
			attempt: "2",
			jobs:    noRunnerJob,
			head:    `[{"workflow_runs":[{"id":7,"run_attempt":2}]},{"workflow_runs":[{"id":8,"run_attempt":2}]}]`,
		},
		{
			name:    "current run is not counted twice",
			run:     secondAttempt,
			attempt: "2",
			jobs:    noRunnerJob,
			head:    `[{"workflow_runs":[{"id":7,"run_attempt":2}]}]`,
			retry:   true,
		},
		{
			name:    "two prior retries on the same head",
			run:     failedRun,
			attempt: "1",
			jobs:    noRunnerJob,
			head:    `[{"workflow_runs":[{"id":8,"run_attempt":3}]}]`,
		},
		{
			name:    "third attempt",
			run:     strings.Replace(secondAttempt, `"run_attempt":2`, `"run_attempt":3`, 1),
			attempt: "3",
			jobs:    noRunnerJob,
		},
		{
			name: "mixed failure is not retried a second time", run: secondAttempt, attempt: "2",
			jobs: noRunnerJob + "\n" + winJobJSON,
		},
		{
			name: "real failure blocks the whole retry", run: failedRun, attempt: "1",
			jobs: noRunnerJob + "\n" + linuxFailJSON,
		},
	}
}

func (s *rerunSuite) TestRetryWindowAndHeadBudget() {
	for _, tt := range retryWindowCases() {
		s.Run(tt.name, func() {
			fake := &rerunFakeRunner{outputs: map[string]string{
				testRunPath:        tt.run,
				testJobsPath:       tt.jobs + "\n" + aggregatorJob,
				testSecondJobsPath: tt.jobs + "\n" + aggregatorJob,
			}}
			if tt.head != "" {
				fake.outputs[testHeadArg] = tt.head
			}

			out, err := s.runRerun(fake, "--ignore", aggregator, "--attempt", tt.attempt)

			s.Require().NoError(err)
			s.Equal(tt.retry, postedFailedJobs(fake), out)
			if tt.retry && tt.attempt == "2" {
				s.Contains(fake.calls, "api --paginate "+testSecondJobsPath+" --jq .jobs[]")
				s.NotContains(fake.calls, "api --paginate "+testJobsPath+" --jq .jobs[]")
			}
		})
	}
}

func (s *rerunSuite) TestCancelledPullRequestWithAcquisitionFailure() {
	run := strings.NewReplacer(`"push"`, `"pull_request"`, `"failure"`, `"cancelled"`).
		Replace(failedRun)
	fake := &rerunFakeRunner{outputs: map[string]string{
		testRunPath: run, testJobsPath: noRunnerJob + "\n" + aggregatorJob, testLatest: "7",
	}}

	_, err := s.runRerun(fake, "--ignore", aggregator)

	s.Require().NoError(err)
	s.True(postedFailedJobs(fake))
}

func postedFailedJobs(fake *rerunFakeRunner) bool {
	return fake.calls[len(fake.calls)-1] == "api -X POST "+testRunPath+"/rerun-failed-jobs"
}
