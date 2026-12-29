package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	cancelledState   = "cancelled"
	pullRequestEvent = "pull_request"

	noRunnerCause = "a macOS job cancelled before a runner picked it up"
	amxCrashCause = "a Windows job that hit a Go runtime fatal error on a host with AMX state on"
	wedgeCause    = "a Windows job cancelled by its time limit while a setup step ran far " +
		"past its own timeout"

	noRunnerReason = "every failed job is " + noRunnerCause
	amxCrashReason = "every failed job is " + amxCrashCause
	mixedReason    = "every failed job is " + noRunnerCause + " or " + amxCrashCause
)

// ghRun holds the workflow run fields the rerun decision reads.
type ghRun struct {
	ID         int64  `json:"id"`
	Attempt    int    `json:"run_attempt"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Event      string `json:"event"`
	HeadBranch string `json:"head_branch"`
	HeadSHA    string `json:"head_sha"`
	WorkflowID int64  `json:"workflow_id"`
	CreatedAt  string `json:"created_at"`
}

// ghJob holds the job fields the rerun decision reads.
type ghJob struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Conclusion  string          `json:"conclusion"`
	RunnerName  string          `json:"runner_name"`
	RunnerID    int64           `json:"runner_id"`
	Labels      []string        `json:"labels"`
	Steps       []ghStep        `json:"steps"`
	CompletedAt json.RawMessage `json:"completed_at"`

	// amxCrash is set from the job log, not from the API.
	amxCrash          bool
	acquisitionFailed bool
	optional          bool
	timedOut          bool
}

type rerunPlan struct {
	rerun       bool
	reason      string
	jobs        []string
	acquisition bool
}

type rerunOptions struct {
	repo    string
	runID   int64
	attempt int
	ignore  map[string]bool
	dryRun  bool
}

type rerunCommand struct {
	runner   commandRunner
	stdout   io.Writer
	optional []string
	cache    map[int64][][]jobAnnotation
}

func rerunCLI(args []string, stdout, stderr io.Writer) int {
	opts, err := parseRerunArgs(args, stderr, os.Getenv)
	if err != nil {
		return 2
	}
	m, err := LoadManifest()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci rerun-no-runner: %v\n", err)
		return 1
	}
	cmd := rerunCommand{runner: execRunner{}, stdout: stdout, optional: optionalRunners(m)}
	if err := cmd.run(context.Background(), opts); err != nil {
		_, _ = fmt.Fprintf(stdout, "::error::%v\n", err)
		return 1
	}
	return 0
}

func parseRerunArgs(
	args []string,
	output io.Writer,
	getenv func(string) string,
) (rerunOptions, error) {
	fs := flag.NewFlagSet("rerun-no-runner", flag.ContinueOnError)
	fs.SetOutput(output)
	repo := fs.String("repo", getenv("GITHUB_REPOSITORY"), "owner/name of the repository")
	runID := fs.Int64("run-id", 0, "workflow run to inspect")
	attempt := fs.Int("attempt", 0, "completed attempt that triggered the retry")
	ignore := fs.String("ignore", "", "comma-separated jobs whose result follows the others")
	dryRun := fs.Bool("dry-run", false, "print the decision without rerunning")
	if err := fs.Parse(args); err != nil {
		return rerunOptions{}, fmt.Errorf("parse flags: %w", err)
	}
	if fs.NArg() > 0 || *repo == "" || *runID <= 0 || *attempt < 0 {
		_, _ = fmt.Fprintln(
			output,
			"usage: ci rerun-no-runner --run-id ID [--attempt N] [--repo R] [--ignore JOBS]",
		)
		return rerunOptions{}, errUnexpectedArgs
	}
	return rerunOptions{
		repo:    *repo,
		runID:   *runID,
		attempt: *attempt,
		ignore:  splitJobList(*ignore),
		dryRun:  *dryRun,
	}, nil
}

func (c rerunCommand) run(ctx context.Context, opts rerunOptions) error {
	var run ghRun
	if err := c.getJSON(ctx, &run, c.runPath(opts)); err != nil {
		return err
	}
	plan, err := c.plan(ctx, opts, run)
	if err != nil {
		return err
	}
	action := "rerunning"
	if opts.dryRun {
		action = "dry run: would rerun"
	}
	c.report(run, plan, action)
	if !plan.rerun || opts.dryRun {
		return nil
	}
	return c.gh(ctx, nil, "-X", "POST", c.runPath(opts)+"/rerun-failed-jobs")
}

func (c rerunCommand) plan(ctx context.Context, opts rerunOptions, run ghRun) (rerunPlan, error) {
	if opts.attempt > 0 && opts.attempt != run.Attempt {
		return rerunPlan{reason: "the completed event no longer matches the current attempt"}, nil
	}
	if blocker := runBlocker(run); blocker != "" {
		return rerunPlan{reason: blocker}, nil
	}
	jobs, err := c.attemptJobs(ctx, opts, run.Attempt)
	if err != nil {
		return rerunPlan{}, err
	}
	c.cache = map[int64][][]jobAnnotation{}
	cancelled, err := c.cancelledOnPurpose(ctx, opts, jobs)
	if err != nil {
		return rerunPlan{reason: logSafe(err.Error())}, nil
	}
	if cancelled {
		return rerunPlan{reason: "the run was cancelled on purpose"}, nil
	}
	if err := c.classifyAcquisitionFailures(ctx, opts, run.Attempt, jobs); err != nil {
		return rerunPlan{}, err
	}
	if !acquisitionOnly(run) {
		c.markAMXCrashes(ctx, opts, jobs)
	}
	if err := c.markTimedOut(ctx, opts, run, jobs); err != nil {
		return rerunPlan{}, err
	}
	markOptional(jobs, c.optional, run.Event)
	return c.guardRetry(ctx, opts, run, selectRerun(run, jobs, opts.ignore))
}

func (c rerunCommand) guardRetry(
	ctx context.Context,
	opts rerunOptions,
	run ghRun,
	plan rerunPlan,
) (rerunPlan, error) {
	if !plan.rerun {
		return plan, nil
	}
	if plan.acquisition {
		available, err := c.hasHeadRetryBudget(ctx, opts, run)
		if err != nil {
			return rerunPlan{}, err
		}
		if !available {
			return rerunPlan{reason: "the head has used its macOS runner retry budget"}, nil
		}
	}
	return c.skipSuperseded(ctx, opts, run, plan)
}

func runBlocker(run ghRun) string {
	if run.Attempt < 1 || run.Attempt > maxAcquisitionRetries {
		return fmt.Sprintf("attempt %d is outside the automatic retry window", run.Attempt)
	}
	if run.Status != "completed" || !retryableConclusion(run) {
		return fmt.Sprintf("run is %s/%s, not completed/failure", run.Status, run.Conclusion)
	}
	return ""
}

func retryableConclusion(run ghRun) bool {
	return run.Conclusion == resultFailure ||
		run.Conclusion == cancelledState && (run.Event == "push" || run.Event == pullRequestEvent)
}

func acquisitionOnly(run ghRun) bool {
	return run.Attempt > 1 || run.Event == pullRequestEvent && run.Conclusion == cancelledState
}

func selectRerun(run ghRun, jobs []ghJob, ignore map[string]bool) rerunPlan {
	if blocker := runBlocker(run); blocker != "" {
		return rerunPlan{reason: blocker}
	}
	set, blocker := retryableJobs(jobs, ignore, acquisitionOnly(run))
	if blocker != "" {
		return rerunPlan{reason: blocker}
	}
	if len(set.names) == 0 {
		return rerunPlan{reason: "no failed jobs outside the ignored ones"}
	}
	return rerunPlan{rerun: true, reason: set.reason(), jobs: set.names, acquisition: set.noRunner}
}

type retryableSet struct {
	names    []string
	noRunner bool
	amxCrash bool
	wedged   bool
}

func (s retryableSet) reason() string {
	switch {
	case s.wedged:
		return "every failed job is " + strings.Join(s.causes(), " or ")
	case s.noRunner && s.amxCrash:
		return mixedReason
	case s.amxCrash:
		return amxCrashReason
	default:
		return noRunnerReason
	}
}

func (s retryableSet) causes() []string {
	var causes []string
	if s.noRunner {
		causes = append(causes, noRunnerCause)
	}
	if s.amxCrash {
		causes = append(causes, amxCrashCause)
	}
	if s.wedged {
		causes = append(causes, wedgeCause)
	}
	return causes
}

func retryableJobs(
	jobs []ghJob,
	ignore map[string]bool,
	acquisitionOnly bool,
) (retryableSet, string) {
	var set retryableSet
	for _, job := range jobs {
		if ignore[job.Name] || job.optional || passed(job.Conclusion) {
			continue
		}
		if !set.add(job, acquisitionOnly) {
			return retryableSet{}, job.describe()
		}
	}
	return set, ""
}

func (s *retryableSet) add(job ghJob, acquisitionOnly bool) bool {
	switch {
	case job.acquisitionFailed:
		s.noRunner = true
	case !acquisitionOnly && job.amxCrash:
		s.amxCrash = true
	case (!acquisitionOnly || job.timedOut) && job.wedgedSetup():
		s.wedged = true
	default:
		return false
	}
	s.names = append(s.names, job.Name)
	return true
}

func (job ghJob) describe() string {
	name, conclusion := logSafe(job.Name), logSafe(job.Conclusion)
	runner, labels := logSafe(job.RunnerName), logSafe(job.Labels)
	return name + " ended " + conclusion + " on runner " + runner + " with labels " + labels
}

func passed(conclusion string) bool {
	return conclusion == "success" || conclusion == "skipped" || conclusion == "neutral"
}

func (c rerunCommand) skipSuperseded(
	ctx context.Context,
	opts rerunOptions,
	run ghRun,
	plan rerunPlan,
) (rerunPlan, error) {
	if run.Event != pullRequestEvent {
		return plan, nil
	}
	var latest bytes.Buffer
	err := c.gh(ctx, &latest, "-X", "GET",
		fmt.Sprintf("repos/%s/actions/workflows/%d/runs", opts.repo, run.WorkflowID),
		"-f", "branch="+run.HeadBranch, "-f", "event="+pullRequestEvent, "-f", "per_page=1",
		"--jq", ".workflow_runs[0].id")
	if err != nil {
		return plan, err
	}
	if id := strings.TrimSpace(latest.String()); id != strconv.FormatInt(run.ID, 10) {
		reason := fmt.Sprintf(
			"a newer run %s exists for branch %s",
			logSafe(id),
			logSafe(run.HeadBranch),
		)
		return rerunPlan{reason: reason}, nil
	}
	return plan, nil
}

func (c rerunCommand) report(run ghRun, plan rerunPlan, action string) {
	if !plan.rerun {
		_, _ = fmt.Fprintf(c.stdout, "run %d: no rerun: %s\n", run.ID, plan.reason)
		return
	}
	_, _ = fmt.Fprintf(
		c.stdout,
		"::notice::run %d: %s failed jobs: %s\n",
		run.ID,
		action,
		plan.reason,
	)
	for _, job := range plan.jobs {
		_, _ = fmt.Fprintf(c.stdout, "  %s\n", logSafe(job))
	}
}

func (c rerunCommand) runPath(opts rerunOptions) string {
	return fmt.Sprintf("repos/%s/actions/runs/%d", opts.repo, opts.runID)
}

func (c rerunCommand) getJSON(ctx context.Context, target any, path string, args ...string) error {
	var out bytes.Buffer
	if err := c.gh(ctx, &out, append(args, path)...); err != nil {
		return err
	}
	if err := json.Unmarshal(out.Bytes(), target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func (c rerunCommand) gh(ctx context.Context, stdout io.Writer, args ...string) error {
	return ghAPI(ctx, c.runner, stdout, args...)
}

// ghAPI runs "gh api" and folds its escaped stderr into the error.
func ghAPI(ctx context.Context, runner commandRunner, stdout io.Writer, args ...string) error {
	if stdout == nil {
		stdout = io.Discard
	}
	var stderr bytes.Buffer
	err := runner.Run(ctx, commandSpec{
		Name:   "gh",
		Args:   append([]string{"api"}, args...),
		Stdout: stdout,
		Stderr: &stderr,
	})
	if err != nil {
		return classifyGHError(err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// logSafe quotes text that pull requests control so it cannot start a workflow
// command: %q escapes line breaks, and the runner's legacy parser matches
// "##[" anywhere in a line.
func logSafe(v any) string {
	return strings.ReplaceAll(fmt.Sprintf("%q", v), "#", `\x23`)
}
