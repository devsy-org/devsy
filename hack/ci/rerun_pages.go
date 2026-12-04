package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	attemptJobPageSize = 30
	jobPageAttempts    = 3
	jobPageBackoff     = 200 * time.Millisecond
)

var ghServerStatus = regexp.MustCompile(`(?m)^gh: [^\r\n]*\(HTTP 5[0-9]{2}\)\r?$`)

type ghServerError struct{ error }

func (e ghServerError) Unwrap() error { return e.error }

func classifyGHError(err error, stderr string) error {
	result := fmt.Errorf("%w: %s", err, logSafe(stderr))
	if ghServerStatus.MatchString(stderr) {
		return ghServerError{result}
	}
	return result
}

type attemptJobsPage struct {
	Total *int    `json:"total_count"`
	Jobs  []ghJob `json:"jobs"`
}

func (c rerunCommand) attemptJobs(
	ctx context.Context,
	opts rerunOptions,
	attempt int,
) ([]ghJob, error) {
	path := fmt.Sprintf(
		"%s/attempts/%d/jobs?per_page=%d",
		c.runPath(opts),
		attempt,
		attemptJobPageSize,
	)
	var jobs []ghJob
	total := -1
	for page := 1; total < 0 || len(jobs) < total; page++ {
		response, err := c.fetchJobPage(ctx, fmt.Sprintf("%s&page=%d", path, page))
		if err != nil {
			return nil, fmt.Errorf(
				"list jobs for run %d attempt %d page %d: %w",
				opts.runID,
				attempt,
				page,
				err,
			)
		}
		if !response.complete(total, len(jobs)) {
			return nil, fmt.Errorf(
				"incomplete jobs for run %d attempt %d page %d",
				opts.runID,
				attempt,
				page,
			)
		}
		total = *response.Total
		jobs = append(jobs, response.Jobs...)
	}
	return jobs, nil
}

func (page attemptJobsPage) complete(total, loaded int) bool {
	return page.Total != nil && *page.Total >= loaded &&
		(total < 0 || total == *page.Total) && page.Jobs != nil &&
		len(page.Jobs) == min(attemptJobPageSize, *page.Total-loaded)
}

func (c rerunCommand) fetchJobPage(ctx context.Context, path string) (attemptJobsPage, error) {
	var result attemptJobsPage
	var err error
	for attempt := 1; attempt <= jobPageAttempts; attempt++ {
		result = attemptJobsPage{}
		err = c.getJSON(ctx, &result, path)
		if !errors.As(err, new(ghServerError)) || attempt == jobPageAttempts {
			break
		}
		if err = waitForJobPage(ctx, time.Duration(attempt)*jobPageBackoff); err != nil {
			break
		}
	}
	return result, err
}

func waitForJobPage(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
