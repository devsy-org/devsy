package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const (
	maxAcquisitionRetries = 2
	acquisitionFailure    = "The job was not acquired by Runner of type hosted even after multiple attempts"
	supersededRequest     = "Canceling since a higher priority waiting request"
)

func (job ghJob) macOSWithoutRunner() bool {
	return (job.Conclusion == cancelledState || job.Conclusion == resultFailure) &&
		job.RunnerName == "" && job.RunnerID == 0 && len(job.Steps) == 0 &&
		slices.ContainsFunc(job.Labels, func(label string) bool {
			return strings.HasPrefix(label, "macos-")
		})
}

type jobAnnotation struct {
	Level   string `json:"annotation_level"`
	Message string `json:"message"`
}

func acquisitionConfirmed(pages [][]jobAnnotation) bool {
	found := false
	for _, page := range pages {
		for _, annotation := range page {
			if annotation.Level != resultFailure {
				continue
			}
			if strings.HasPrefix(annotation.Message, supersededRequest) {
				return false
			}
			found = found || annotation.Message == acquisitionFailure
		}
	}
	return found
}

func (c rerunCommand) markAcquisitionFailures(
	ctx context.Context,
	opts rerunOptions,
	jobs []ghJob,
) {
	for i := range jobs {
		if !opts.ignore[jobs[i].Name] && jobs[i].macOSWithoutRunner() {
			jobs[i].acquisitionFailed = c.confirmAcquisitionFailure(ctx, opts, jobs[i].ID)
		}
	}
}

func (c rerunCommand) confirmAcquisitionFailure(
	ctx context.Context,
	opts rerunOptions,
	jobID int64,
) bool {
	path := fmt.Sprintf("repos/%s/check-runs/%d/annotations", opts.repo, jobID)
	var pages [][]jobAnnotation
	err := c.getJSON(ctx, &pages, path, "--paginate", "--slurp")
	if err != nil {
		_, _ = fmt.Fprintf(
			c.stdout,
			"::warning::job %d: cannot confirm runner acquisition failure: %v\n",
			jobID,
			err,
		)
		return false
	}
	return acquisitionConfirmed(pages)
}

func (c rerunCommand) hasHeadRetryBudget(
	ctx context.Context,
	opts rerunOptions,
	run ghRun,
) (bool, error) {
	if run.HeadSHA == "" || run.WorkflowID <= 0 {
		return false, fmt.Errorf("missing head or workflow identity for run %d", run.ID)
	}
	var pages []struct {
		Runs []ghRun `json:"workflow_runs"`
	}
	path := fmt.Sprintf("repos/%s/actions/workflows/%d/runs", opts.repo, run.WorkflowID)
	err := c.getJSON(ctx, &pages, path, "--paginate", "--slurp", "-X", "GET",
		"-f", "head_sha="+run.HeadSHA, "-f", "per_page=100")
	if err != nil {
		return false, err
	}
	// GitHub does not distinguish manual retries in run history. Count them too.
	used := run.Attempt - 1
	for _, page := range pages {
		used += retriesOnOtherRuns(page.Runs, run.ID)
	}
	return used < maxAcquisitionRetries, nil
}

func retriesOnOtherRuns(runs []ghRun, currentID int64) int {
	retries := 0
	for _, run := range runs {
		if run.ID != currentID {
			retries += max(0, run.Attempt-1)
		}
	}
	return retries
}
