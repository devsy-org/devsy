package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

func (f *rerunFakeRunner) writeJobPage(spec commandSpec) error {
	path := spec.Args[1]
	if f.pageFailures[path] > 0 {
		f.pageFailures[path]--
		_, _ = io.WriteString(spec.Stderr, "gh: Server Error (HTTP 502)\n")
		return errors.New("exit status 1")
	}
	if page, ok := f.jobPages[path]; ok {
		_, err := io.WriteString(spec.Stdout, page)
		return err
	}
	if stream, ok := f.outputs[path]; ok {
		return writeSingleJobPage(spec.Stdout, stream)
	}
	return errors.New("unexpected job page: " + path)
}

func writeSingleJobPage(out io.Writer, stream string) error {
	jobs := make([]json.RawMessage, 0)
	decoder := json.NewDecoder(strings.NewReader(stream))
	for decoder.More() {
		var job json.RawMessage
		if err := decoder.Decode(&job); err != nil {
			return err
		}
		jobs = append(jobs, job)
	}
	return json.NewEncoder(out).Encode(map[string]any{"total_count": len(jobs), "jobs": jobs})
}

const testLastJobsPage = testRunPath + "/attempts/1/jobs?per_page=30&page=4"

func fourJobPages(lastJobs ...string) map[string]string {
	pages := make(map[string]string)
	for i := 1; i <= 3; i++ {
		path := strings.TrimSuffix(testJobsPath, "1") + fmt.Sprint(i)
		pages[path] = fullAttemptPageJSON(strings.Repeat(passedJob+",", 29) + passedJob)
	}
	lastJobs = append(lastJobs, slices.Repeat([]string{passedJob}, 11-len(lastJobs))...)
	pages[testLastJobsPage] = fullAttemptPageJSON(strings.Join(lastJobs, ","))
	return pages
}

func fullAttemptPageJSON(csv string) string {
	return `{"total_count":101,"jobs":[` + csv + `]}`
}

func (s *rerunSuite) TestAttemptJobsFindsLateAcquisitionFailure() {
	fake := &rerunFakeRunner{
		outputs:      map[string]string{testRunPath: failedRun},
		jobPages:     fourJobPages(noRunnerJob, aggregatorJob),
		pageFailures: map[string]int{testLastJobsPage: 2},
	}

	out, err := s.runRerun(fake, "--ignore", aggregator)

	s.Require().NoError(err)
	s.True(postedFailedJobs(fake))
	s.Contains(out, noRunnerReason)
	s.Equal(3, countPageCalls(fake, testLastJobsPage))
	s.Equal(1, countPageCalls(fake, testJobsPath))
}

func (s *rerunSuite) TestAttemptJobsFindsLateTestFailure() {
	fake := &rerunFakeRunner{
		outputs:  map[string]string{testRunPath: failedRun},
		jobPages: fourJobPages(aggregatorJob, linuxFailJSON),
	}
	fake.jobPages[testJobsPath] = fullAttemptPageJSON(
		strings.Repeat(passedJob+",", 29) + noRunnerJob,
	)

	out, err := s.runRerun(fake, "--ignore", aggregator)

	s.Require().NoError(err)
	s.False(postedFailedJobs(fake))
	s.Contains(out, "no rerun: ")
	s.Contains(out, `ended "failure"`)
	s.Equal(1, countPageCalls(fake, testLastJobsPage))
}

func (s *rerunSuite) TestAttemptJobsAbortsOnPersistentServerError() {
	fake := &rerunFakeRunner{
		outputs:      map[string]string{testRunPath: failedRun},
		jobPages:     fourJobPages(aggregatorJob, linuxFailJSON),
		pageFailures: map[string]int{testLastJobsPage: 3},
	}
	fake.jobPages[testJobsPath] = fullAttemptPageJSON(
		strings.Repeat(passedJob+",", 29) + noRunnerJob,
	)

	out, err := s.runRerun(fake, "--ignore", aggregator)

	s.Require().ErrorContains(err, "list jobs for run 7 attempt 1 page 4")
	s.ErrorContains(err, "HTTP 502")
	s.Empty(out)
	s.False(postedFailedJobs(fake))
	s.Equal(3, countPageCalls(fake, testLastJobsPage))
	s.Equal(1, countPageCalls(fake, testJobsPath))
}

func (s *rerunSuite) TestAttemptJobsRejectsTruncatedPage() {
	fake := &rerunFakeRunner{
		outputs:  map[string]string{testRunPath: failedRun},
		jobPages: map[string]string{testJobsPath: fullAttemptPageJSON(noRunnerJob)},
	}

	_, err := s.runRerun(fake)

	s.Require().ErrorContains(err, "incomplete jobs for run 7 attempt 1 page 1")
	s.False(postedFailedJobs(fake))
	s.Equal(1, countPageCalls(fake, testJobsPath))
}

func countPageCalls(fake *rerunFakeRunner, path string) int {
	count := 0
	for _, call := range fake.calls {
		if call == "api "+path {
			count++
		}
	}
	return count
}
