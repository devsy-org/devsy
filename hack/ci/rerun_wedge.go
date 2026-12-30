package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// wedgeStepOverrun is how long a WSL2 setup step may run before the host is
// presumed stuck. Every step in wedgeSetupSteps has a 5 minute step timeout,
// and the podman one also has an in-process deadline of 280 seconds plus a
// detached sentinel that stops the step tree at 285 seconds. A step still
// unfinished 2 minutes after its own timeout means the runner is not
// responding.
const wedgeStepOverrun = 7 * time.Minute

// wedgeSetupSteps are the Windows steps that bring up WSL2. When the host
// hangs there, no timer inside the job fires and no log is uploaded, so the
// job only ends when GitHub cancels it at the job time limit.
var wedgeSetupSteps = []string{
	"start podman (Windows)",
	"setup WSL2 Ubuntu",
	"setup WSL2 Ubuntu (retry)",
}

// apiTime reads an API timestamp and returns the zero time for a null or
// malformed one, so a bad value disables only the check that needs it instead
// of failing the decode of the whole job list.
func apiTime(raw json.RawMessage) time.Time {
	var parsed time.Time
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return time.Time{}
	}
	return parsed
}

// ghStep holds the step fields the wedge check reads.
type ghStep struct {
	Name       string          `json:"name"`
	Conclusion string          `json:"conclusion"`
	StartedAt  json.RawMessage `json:"started_at"`
}

func (job ghJob) isWindows() bool {
	return slices.ContainsFunc(job.Labels, func(label string) bool {
		return strings.HasPrefix(label, "windows")
	})
}

const timeLimitExceeded = "The job has exceeded the maximum execution time"

func (c rerunCommand) markTimedOut(
	ctx context.Context,
	opts rerunOptions,
	run ghRun,
	jobs []ghJob,
) error {
	if run.Attempt != 1 || run.Event != pullRequestEvent || run.Conclusion != cancelledState {
		return nil
	}
	for i := range jobs {
		if opts.ignore[jobs[i].Name] || !jobs[i].wedgedSetup() {
			continue
		}
		pages, err := c.annotations(ctx, opts, jobs[i].ID)
		if err != nil {
			return fmt.Errorf("read why job %d was cancelled: %w", jobs[i].ID, err)
		}
		jobs[i].timedOut = slices.ContainsFunc(slices.Concat(pages...), func(a jobAnnotation) bool {
			return strings.HasPrefix(a.Message, timeLimitExceeded)
		})
	}
	return nil
}

// wedgedSetup reports a Windows job cancelled while one of its WSL2 setup
// steps was still running long past that step's own timeout.
func (job ghJob) wedgedSetup() bool {
	end := apiTime(job.CompletedAt)
	if job.Conclusion != cancelledState || end.IsZero() || !job.isWindows() {
		return false
	}
	return slices.ContainsFunc(job.Steps, func(step ghStep) bool {
		return step.stuckAt(end)
	})
}

func (step ghStep) stuckAt(end time.Time) bool {
	started := apiTime(step.StartedAt)
	unfinished := step.Conclusion == "" || step.Conclusion == cancelledState
	return unfinished && !started.IsZero() &&
		slices.Contains(wedgeSetupSteps, step.Name) &&
		end.Sub(started) > wedgeStepOverrun
}
