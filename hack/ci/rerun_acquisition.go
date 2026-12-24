package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const (
	maxAcquisitionRetries = 5
	acquisitionFailure    = "The job was not acquired by Runner of type hosted even after multiple attempts"
	supersededRequest     = "Canceling since a higher priority waiting request"
	cancelledByPerson     = "The run was canceled by "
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

func (c rerunCommand) cancelledOnPurpose(
	ctx context.Context,
	opts rerunOptions,
	jobs []ghJob,
) (bool, error) {
	for _, job := range jobs {
		if job.Conclusion != cancelledState || opts.ignore[job.Name] {
			continue
		}
		pages, err := c.annotations(ctx, opts, job.ID)
		if err != nil {
			return false, fmt.Errorf("read why job %d was cancelled: %w", job.ID, err)
		}
		if slices.ContainsFunc(slices.Concat(pages...), func(a jobAnnotation) bool {
			return strings.HasPrefix(a.Message, cancelledByPerson)
		}) {
			return true, nil
		}
	}
	return false, nil
}

func (c rerunCommand) annotations(
	ctx context.Context,
	opts rerunOptions,
	jobID int64,
) ([][]jobAnnotation, error) {
	if pages, ok := c.cache[jobID]; ok {
		return pages, nil
	}
	path := fmt.Sprintf("repos/%s/check-runs/%d/annotations", opts.repo, jobID)
	var pages [][]jobAnnotation
	err := c.getJSON(ctx, &pages, path, "--paginate", "--slurp")
	if err == nil && c.cache != nil {
		c.cache[jobID] = pages
	}
	return pages, err
}

func (c rerunCommand) markAcquisitionFailures(
	ctx context.Context,
	opts rerunOptions,
	jobs []ghJob,
) []int {
	var unannotated []int
	for i := range jobs {
		if !opts.ignore[jobs[i].Name] && jobs[i].macOSWithoutRunner() {
			confirmed, empty := c.checkAcquisition(ctx, opts, jobs[i].ID)
			jobs[i].acquisitionFailed = confirmed
			if empty && !apiTime(jobs[i].CompletedAt).IsZero() {
				unannotated = append(unannotated, i)
			}
		}
	}
	return unannotated
}

func (c rerunCommand) classifyAcquisitionFailures(
	ctx context.Context,
	opts rerunOptions,
	attempt int,
	jobs []ghJob,
) error {
	unannotated := c.markAcquisitionFailures(ctx, opts, jobs)
	if attempt == 1 || len(unannotated) == 0 {
		return nil
	}
	previous, err := c.attemptJobs(ctx, opts, attempt-1)
	if err != nil {
		return err
	}
	for _, i := range unannotated {
		completed := apiTime(jobs[i].CompletedAt)
		match := slices.IndexFunc(previous, func(prior ghJob) bool {
			return prior.Name == jobs[i].Name && prior.macOSWithoutRunner() &&
				apiTime(prior.CompletedAt).Equal(completed)
		})
		if match >= 0 {
			jobs[i].acquisitionFailed, _ = c.checkAcquisition(ctx, opts, previous[match].ID)
		}
	}
	return nil
}

func (c rerunCommand) checkAcquisition(
	ctx context.Context,
	opts rerunOptions,
	jobID int64,
) (bool, bool) {
	pages, err := c.annotations(ctx, opts, jobID)
	if err != nil {
		_, _ = fmt.Fprintf(
			c.stdout,
			"::warning::job %d: cannot confirm runner acquisition failure: %v\n",
			jobID,
			err,
		)
		return false, false
	}
	return acquisitionConfirmed(pages), len(pages) == 1 && len(pages[0]) == 0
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
