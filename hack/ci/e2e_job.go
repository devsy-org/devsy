package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const microsandboxRunCommand = "run"

var errSuitesFailed = errors.New("suites failed")

type suiteResult struct {
	label string
	err   error
	took  time.Duration
}

type e2eJob struct {
	run     func(context.Context, Suite) error
	stdout  io.Writer
	summary io.Writer
}

func (j e2eJob) all(ctx context.Context, suites []Suite) error {
	results := make([]suiteResult, 0, len(suites))
	var failed []string
	for _, s := range suites {
		_, _ = fmt.Fprintf(j.stdout, "::group::suite %s\n", s.Label)
		start := time.Now()
		err := j.run(ctx, s)
		_, _ = fmt.Fprintln(j.stdout, "::endgroup::")
		results = append(results, suiteResult{label: s.Label, err: err, took: time.Since(start)})
		if err != nil {
			failed = append(failed, s.Label)
			_, _ = fmt.Fprintf(j.stdout, "::error title=E2E suite %s failed::%v\n", s.Label, err)
		}
	}
	j.writeSummary(results)
	if len(failed) > 0 {
		return fmt.Errorf("%w: %s", errSuitesFailed, strings.Join(failed, ", "))
	}
	return nil
}

func (j e2eJob) writeSummary(results []suiteResult) {
	_, _ = fmt.Fprintln(j.summary, "| Suite | Result | Time | Run it alone |")
	_, _ = fmt.Fprintln(j.summary, "|---|---|---|---|")
	for _, r := range results {
		outcome := "passed"
		if r.err != nil {
			outcome = "**failed**"
		}
		_, _ = fmt.Fprintf(
			j.summary,
			"| %s | %s | %s | `gh workflow run pr-ci.yml --ref <branch> -f suite=%s` |\n",
			r.label,
			outcome,
			r.took.Round(time.Second),
			r.label,
		)
	}
}

func microsandboxSpec(helper string, s Suite, stdout, stderr io.Writer) commandSpec {
	mode := s.ProviderMode
	if mode == "" {
		mode = defaultProviderMode
	}
	return commandSpec{
		Name: helper,
		Args: []string{
			microsandboxRunCommand, "--label", s.Label,
			"--expected-count", strconv.Itoa(s.ExpectedSpecCount),
			"--provider-mode", mode,
		},
		Env:    []string{"TEST_TIMEOUT=" + s.TestTimeout},
		Stdout: stdout,
		Stderr: stderr,
	}
}

type discardSummary struct{ io.Writer }

func (discardSummary) Close() error { return nil }

func openStepSummary(path string) (io.WriteCloser, error) {
	if path == "" {
		return discardSummary{io.Discard}, nil
	}
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}
