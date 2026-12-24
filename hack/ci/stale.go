package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

const completedStatus = "completed"

type closedPull struct {
	sha      string
	branch   string
	closedAt string
}

func (p closedPull) owns(run ghRun) bool {
	if run.HeadSHA != p.sha || (p.branch != "" && run.HeadBranch != p.branch) {
		return false
	}
	closed, err := time.Parse(time.RFC3339, p.closedAt)
	if err != nil {
		return true
	}
	created, err := time.Parse(time.RFC3339, run.CreatedAt)
	return err != nil || !created.After(closed)
}

func cancelStaleCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cancel-stale", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", os.Getenv("GITHUB_REPOSITORY"), "owner/name of the repository")
	var pull closedPull
	fs.StringVar(&pull.sha, "sha", "", "head commit of the closed pull request")
	fs.StringVar(&pull.branch, "branch", "", "head branch of the closed pull request")
	fs.StringVar(&pull.closedAt, "closed-at", "", "when the pull request was closed")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *repo == "" || pull.sha == "" {
		_, _ = fmt.Fprintln(
			stderr,
			"usage: ci cancel-stale --sha SHA [--branch B] [--closed-at T] [--repo R]",
		)
		return 2
	}
	cmd := rerunCommand{runner: execRunner{}, stdout: stdout}
	if err := cmd.cancelStale(context.Background(), *repo, pull); err != nil {
		_, _ = fmt.Fprintf(stdout, "::error::%v\n", err)
		return 1
	}
	return 0
}

func (c rerunCommand) cancelStale(ctx context.Context, repo string, pull closedPull) error {
	var list struct {
		Runs []ghRun `json:"workflow_runs"`
	}
	err := c.getJSON(
		ctx,
		&list,
		fmt.Sprintf("repos/%s/actions/runs", repo),
		"-X",
		"GET",
		"-f",
		"head_sha="+pull.sha,
		"-f",
		"event="+pullRequestEvent,
		"-f",
		"per_page=100",
	)
	if err != nil {
		return err
	}
	for _, run := range list.Runs {
		if run.Status == completedStatus || !pull.owns(run) {
			continue
		}
		path := fmt.Sprintf("repos/%s/actions/runs/%d/cancel", repo, run.ID)
		if err := c.gh(ctx, nil, "-X", "POST", path); err != nil {
			_, _ = fmt.Fprintf(c.stdout, "::warning::run %d: %v\n", run.ID, err)
			continue
		}
		_, _ = fmt.Fprintf(c.stdout, "cancelled run %d\n", run.ID)
	}
	return nil
}
