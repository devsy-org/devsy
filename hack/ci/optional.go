package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const (
	unitTestsJob      = "unit-tests"
	unitJobNamePrefix = "Unit Tests ("
)

func optionalRunners(m *Manifest) []string {
	var labels []string
	for _, r := range m.Unit.Runners {
		if r.OptionalWithoutRunner {
			labels = append(labels, r.Runner)
		}
	}
	return labels
}

func optionalEvent(event string) bool {
	return event == pushEvent || event == pullRequestEvent
}

func (r UnitRunner) skipped(event string) bool {
	return r.SkipOnPullRequestPush && optionalEvent(event)
}

func skippedRunners(m *Manifest, event string) []string {
	var labels []string
	for _, r := range m.Unit.Runners {
		if r.skipped(event) {
			labels = append(labels, r.Runner)
		}
	}
	return labels
}

func markOptional(jobs []ghJob, labels []string, event string) {
	if !optionalEvent(event) {
		return
	}
	for i := range jobs {
		jobs[i].optional = jobs[i].acquisitionFailed &&
			slices.ContainsFunc(jobs[i].Labels, func(label string) bool {
				return slices.Contains(labels, label)
			})
	}
}

func (c successCheck) waiveOptionalRunners(
	needs map[string]neededJob,
	event string,
) map[string]neededJob {
	unit, ok := needs[unitTestsJob]
	if !ok || unit.Result == resultSuccess || unit.Result == resultSkipped ||
		len(c.optional) == 0 || !optionalEvent(event) {
		return needs
	}
	waived, err := c.unitJobsWithoutRunner(context.Background(), event)
	if err != nil {
		_, _ = fmt.Fprintf(c.stdout, "::warning::cannot inspect unit test jobs: %v\n", err)
		return needs
	}
	if len(waived) == 0 {
		return needs
	}
	_, _ = fmt.Fprintf(
		c.stdout,
		"::warning::not tested, no runner: %s. The nightly run covers it.\n",
		strings.Join(waived, ", "),
	)
	unit.Result = resultSuccess
	needs = maps.Clone(needs)
	needs[unitTestsJob] = unit
	return needs
}

func (c successCheck) unitJobsWithoutRunner(ctx context.Context, event string) ([]string, error) {
	runID, err := strconv.ParseInt(c.getenv("GITHUB_RUN_ID"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("read GITHUB_RUN_ID: %w", err)
	}
	attempt, err := strconv.Atoi(c.getenv("GITHUB_RUN_ATTEMPT"))
	if err != nil {
		return nil, fmt.Errorf("read GITHUB_RUN_ATTEMPT: %w", err)
	}
	jobs, err := c.classifiedUnitJobs(ctx, runID, attempt)
	if err != nil {
		return nil, err
	}
	markOptional(jobs, c.optional, event)
	var waived []string
	for _, job := range jobs {
		switch {
		case passed(job.Conclusion):
		case job.optional:
			waived = append(waived, logSafe(job.Name))
		default:
			return nil, nil
		}
	}
	return waived, nil
}

func (c successCheck) classifiedUnitJobs(
	ctx context.Context,
	runID int64,
	attempt int,
) ([]ghJob, error) {
	cmd := rerunCommand{runner: c.runner, stdout: c.stdout}
	opts := rerunOptions{repo: c.getenv("GITHUB_REPOSITORY"), runID: runID, attempt: attempt}
	jobs, err := cmd.attemptJobs(ctx, opts, attempt)
	if err != nil {
		return nil, err
	}
	jobs = slices.DeleteFunc(jobs, func(job ghJob) bool {
		return !strings.HasPrefix(job.Name, unitJobNamePrefix)
	})
	if err := cmd.classifyAcquisitionFailures(ctx, opts, attempt, jobs); err != nil {
		return nil, err
	}
	return jobs, nil
}
