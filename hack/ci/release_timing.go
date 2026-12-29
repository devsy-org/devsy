package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"text/tabwriter"
	"time"
)

const (
	releaseTimingName = "release-timing"
	macPackaging      = "Build Desktop App (macos)"
	finalizeRelease   = "Finalize Release"
	releaseWorkflow   = ".github/workflows/release.yml"
)

type releaseRun struct {
	ghRun
	Path string `json:"path"`
}

type releasePage struct {
	Total int          `json:"total_count"`
	Jobs  []releaseJob `json:"jobs"`
}

type releaseJob struct {
	ghJob
	Created time.Time `json:"created_at"`
	Started time.Time `json:"started_at"`
}

type releaseTiming struct {
	run                                              releaseRun
	created, requested, started, packaged, finalized time.Time
	unassigned                                       int
}

func releaseTimingCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(releaseTimingName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	defaultRepo := cmp.Or(os.Getenv("GITHUB_REPOSITORY"), "devsy-org/devsy")
	repo := fs.String("repo", defaultRepo, "owner/name of the repository")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 || *repo == "" {
		_, _ = fmt.Fprintln(stderr, "usage: ci release-timing [--repo OWNER/REPO] RUN_ID...")
		return 2
	}
	ids := make([]int64, fs.NArg())
	for i, arg := range fs.Args() {
		id, err := strconv.ParseInt(arg, 10, 64)
		if err != nil || id < 1 {
			_, _ = fmt.Fprintf(stderr, "invalid release run ID: %s\n", logSafe(arg))
			return 2
		}
		ids[i] = id
	}
	cmd := rerunCommand{runner: execRunner{}, stdout: stdout}
	if err := cmd.releaseReport(context.Background(), *repo, ids); err != nil {
		_, _ = fmt.Fprintf(stderr, "ci release-timing: %v\n", err)
		return 1
	}
	return 0
}

func (c rerunCommand) releaseReport(ctx context.Context, repo string, ids []int64) error {
	table := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(
		table,
		"Run\tRef\tResult\tAttempts\tNo runner\tTo request\tWait/retry\tMac build\tAfter Mac\tTotal",
	)
	for _, id := range ids {
		row, err := c.releaseTimes(ctx, rerunOptions{repo: repo, runID: id})
		if err != nil {
			return fmt.Errorf("run %d: %w", id, err)
		}
		row.write(table)
	}
	return table.Flush()
}

func (c rerunCommand) releaseTimes(ctx context.Context, opts rerunOptions) (releaseTiming, error) {
	var timing releaseTiming
	path := c.runPath(opts)
	if err := c.getJSON(ctx, &timing.run, path); err != nil {
		return timing, err
	}
	if timing.run.Path != releaseWorkflow {
		return timing, errors.New("not a Release workflow run")
	}
	created, err := time.Parse(time.RFC3339, timing.run.CreatedAt)
	if err != nil {
		return timing, fmt.Errorf("workflow creation time: %w", err)
	}
	timing.created = created
	var pages []releasePage
	err = c.getJSON(ctx, &pages, path+"/jobs?filter=all&per_page=100", "--paginate", "--slurp")
	if err != nil {
		return timing, err
	}
	if err := timing.collect(pages); err != nil {
		return timing, err
	}
	return timing, nil
}

func (t *releaseTiming) collect(pages []releasePage) error {
	var count int
	for _, page := range pages {
		if page.Total != pages[0].Total || page.Jobs == nil {
			return errors.New("inconsistent release job pages")
		}
		count += len(page.Jobs)
		for i := range page.Jobs {
			t.observe(&page.Jobs[i])
		}
	}
	if len(pages) == 0 || count != pages[0].Total {
		return errors.New("incomplete release job history")
	}
	return nil
}

func (t *releaseTiming) observe(job *releaseJob) {
	if job.Created.IsZero() || job.Conclusion == resultSkipped {
		return
	}
	end := apiTime(job.CompletedAt)
	if !end.IsZero() && end.Before(job.Created) {
		return
	}
	switch job.Name {
	case macPackaging:
		t.observePackaging(job, end)
	case finalizeRelease:
		t.observeFinalization(job, end)
	}
}

func (t *releaseTiming) observeFinalization(job *releaseJob, end time.Time) {
	if job.Conclusion == resultSuccess && earlier(end, t.finalized) {
		t.finalized = end
	}
}

func (t *releaseTiming) observePackaging(job *releaseJob, end time.Time) {
	if earlier(job.Created, t.requested) {
		t.requested = job.Created
	}
	if job.macOSWithoutRunner() {
		t.unassigned++
	}
	if job.Conclusion == resultSuccess && earlier(end, t.packaged) {
		t.started, t.packaged = job.Started, end
	}
}

func earlier(candidate, current time.Time) bool {
	return !candidate.IsZero() && (current.IsZero() || candidate.Before(current))
}

func elapsed(from, to time.Time) string {
	if from.IsZero() || to.Before(from) {
		return "-"
	}
	return to.Sub(from).Round(time.Second).String()
}

func (t *releaseTiming) write(w io.Writer) {
	_, _ = fmt.Fprintf(
		w,
		"%d\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\t%s\n",
		t.run.ID,
		logSafe(t.run.HeadBranch),
		cmp.Or(t.run.Conclusion, t.run.Status),
		t.run.Attempt,
		t.unassigned,
		elapsed(t.created, t.requested),
		elapsed(t.requested, t.started),
		elapsed(
			t.started,
			t.packaged,
		),
		elapsed(t.packaged, t.finalized),
		elapsed(t.created, t.finalized),
	)
}
