package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
)

const completedStatus = "completed"

func cancelStaleCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cancel-stale", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", os.Getenv("GITHUB_REPOSITORY"), "owner/name of the repository")
	sha := fs.String("sha", "", "head commit of the closed pull request")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *repo == "" || *sha == "" {
		_, _ = fmt.Fprintln(stderr, "usage: ci cancel-stale --sha SHA [--repo R]")
		return 2
	}
	cmd := rerunCommand{runner: execRunner{}, stdout: stdout}
	if err := cmd.cancelStale(context.Background(), *repo, *sha); err != nil {
		_, _ = fmt.Fprintf(stdout, "::error::%v\n", err)
		return 1
	}
	return 0
}

func (c rerunCommand) cancelStale(ctx context.Context, repo, sha string) error {
	var list struct {
		Runs []ghRun `json:"workflow_runs"`
	}
	err := c.getJSON(ctx, &list, fmt.Sprintf("repos/%s/actions/runs", repo),
		"-X", "GET", "-f", "head_sha="+sha, "-f", "event="+pullRequestEvent, "-f", "per_page=100")
	if err != nil {
		return err
	}
	for _, run := range list.Runs {
		if run.Status == completedStatus || run.HeadSHA != sha {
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
