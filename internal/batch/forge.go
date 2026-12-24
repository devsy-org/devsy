package batch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

type ChecksState string

const (
	ChecksNone    ChecksState = "none"
	ChecksPending ChecksState = "pending"
	ChecksPassing ChecksState = "passing"
	ChecksFailing ChecksState = "failing"
)

const (
	pullRequestOpen   = "OPEN"
	pullRequestMerged = "MERGED"
)

type NewPullRequest struct {
	Repo  string
	Base  string
	Head  string
	Title string
	Body  string
}

type PullRequestState struct {
	State     string      `json:"state"`
	Draft     bool        `json:"draft"`
	Mergeable string      `json:"mergeable"`
	Review    string      `json:"review"`
	Checks    ChecksState `json:"checks"`
	Head      string      `json:"head"`
}

type Forge interface {
	Supports(repo string) bool
	Find(ctx context.Context, repo, branch string) (string, error)
	Create(ctx context.Context, pr NewPullRequest) (string, error)
	View(ctx context.Context, url string) (PullRequestState, error)
	Merge(ctx context.Context, url string, opts MergeOptions) error
}

type MergeOptions struct {
	Method string
	Head   string
}

var githubRegex = regexp.MustCompile(
	`^(?:https://(?:[^@/]+@)?github\.com/|git@github\.com:|ssh://git@github\.com/)` +
		`([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

type GitHubCLI struct{}

func (GitHubCLI) Supports(repo string) bool {
	return githubRegex.MatchString(repo)
}

func slugOf(repo string) string {
	match := githubRegex.FindStringSubmatch(repo)
	if match == nil {
		return repo
	}
	return "github.com/" + match[1]
}

func (g GitHubCLI) Find(ctx context.Context, repo, branch string) (string, error) {
	return g.run(ctx, "pr", "list", "--repo", slugOf(repo), "--head", branch,
		"--state", "open", "--json", "url", "--jq", ".[0].url // empty")
}

func (g GitHubCLI) Create(ctx context.Context, pr NewPullRequest) (string, error) {
	return g.run(ctx, "pr", "create", "--repo", slugOf(pr.Repo),
		"--base", pr.Base, "--head", pr.Head, "--title="+pr.Title, "--body="+pr.Body)
}

func (g GitHubCLI) View(ctx context.Context, url string) (PullRequestState, error) {
	out, err := g.run(ctx, "pr", "view", url, "--json",
		"state,isDraft,mergeable,reviewDecision,statusCheckRollup,headRefOid")
	if err != nil {
		return PullRequestState{}, err
	}
	return parsePullRequest([]byte(out))
}

func (g GitHubCLI) Merge(ctx context.Context, url string, opts MergeOptions) error {
	_, err := g.run(ctx, "pr", "merge", url, "--"+opts.Method, "--match-head-commit", opts.Head)
	return err
}

func (GitHubCLI) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...) //nolint:gosec // fixed binary
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("gh %s %s: %w: %s",
			args[0], args[1], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

type checkRun struct {
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
}

func (c checkRun) state() ChecksState {
	result := c.State
	if result == "" {
		if c.Status != "COMPLETED" {
			return ChecksPending
		}
		result = c.Conclusion
	}
	switch {
	case slices.Contains([]string{"SUCCESS", "NEUTRAL", "SKIPPED"}, result):
		return ChecksPassing
	case slices.Contains([]string{"PENDING", "EXPECTED"}, result):
		return ChecksPending
	default:
		return ChecksFailing
	}
}

func parsePullRequest(data []byte) (PullRequestState, error) {
	var view struct {
		State             string     `json:"state"`
		IsDraft           bool       `json:"isDraft"`
		Mergeable         string     `json:"mergeable"`
		ReviewDecision    string     `json:"reviewDecision"`
		HeadRefOid        string     `json:"headRefOid"`
		StatusCheckRollup []checkRun `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(data, &view); err != nil {
		return PullRequestState{}, fmt.Errorf("parse pull request: %w", err)
	}
	return PullRequestState{
		State:     view.State,
		Draft:     view.IsDraft,
		Mergeable: view.Mergeable,
		Review:    view.ReviewDecision,
		Head:      view.HeadRefOid,
		Checks:    rollup(view.StatusCheckRollup),
	}, nil
}

func rollup(checks []checkRun) ChecksState {
	states := make([]ChecksState, 0, len(checks))
	for _, check := range checks {
		states = append(states, check.state())
	}
	for _, state := range []ChecksState{ChecksFailing, ChecksPending, ChecksPassing} {
		if slices.Contains(states, state) {
			return state
		}
	}
	return ChecksNone
}
