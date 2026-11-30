package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const (
	suitesManifestPath = "hack/ci/suites.yaml"
	fullE2ELabel       = "full-e2e"
)

var (
	errNoBaseCommit  = errors.New("no usable base commit")
	baseCommitFormat = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

// pullRequestRef names the pull request a selection is for. The changed files
// alone cannot say whether it carries the full-e2e label or which suites it
// edits in the manifest.
type pullRequestRef struct {
	Repo    string
	Number  string
	BaseSHA string
}

// pullPlanner widens a pull request selection with what only GitHub and the
// base commit know. Anything it cannot read runs every suite, so a failure
// here costs time and never coverage.
type pullPlanner struct {
	runner commandRunner
	dir    string
	stderr io.Writer
}

func (p pullPlanner) widen(
	ctx context.Context, m *Manifest, opts selectionOptions,
) selectionOptions {
	if opts.mode != selectionModePR {
		return opts
	}
	if reason, labelled := p.labelReason(ctx, opts.pr); reason != "" {
		opts.fullE2ELabel = labelled
		return p.runEverything(opts, reason)
	}
	edited, err := p.editedSuites(ctx, m, opts)
	if err != nil {
		return p.runEverything(
			opts, fmt.Sprintf("cannot compare the suites with the base: %v", err),
		)
	}
	opts.editedSuites = edited
	return opts
}

func (p pullPlanner) runEverything(opts selectionOptions, reason string) selectionOptions {
	_, _ = fmt.Fprintf(p.stderr, "ci matrix: running every suite: %s\n", reason)
	opts.fullRun = true
	return opts
}

// labelReason returns why the pull request runs every suite, or "" when it
// has no full-e2e label. The bool is true only for the label itself, which is
// a request to run every suite even when no Go file changed; an unreadable
// label list only widens the suites that were going to run anyway. The labels
// are read live, because a rerun replays the event payload from when the run
// first started.
func (p pullPlanner) labelReason(ctx context.Context, pr pullRequestRef) (string, bool) {
	if pr.Number == "" {
		return "", false
	}
	if pr.Repo == "" {
		return "cannot read the pull request labels: no repository", false
	}
	var out bytes.Buffer
	path := fmt.Sprintf("repos/%s/issues/%s/labels?per_page=100", pr.Repo, pr.Number)
	if err := ghAPI(ctx, p.runner, &out, path, "--jq", ".[].name"); err != nil {
		return fmt.Sprintf("cannot read the pull request labels: %v", err), false
	}
	if slices.Contains(strings.Split(strings.TrimSpace(out.String()), "\n"), fullE2ELabel) {
		return "the pull request has the " + fullE2ELabel + " label", true
	}
	return "", false
}

// editedSuites returns the suites whose entry differs from the base commit's
// manifest. A pull request that does not touch the manifest edits none.
func (p pullPlanner) editedSuites(
	ctx context.Context, m *Manifest, opts selectionOptions,
) (map[string]bool, error) {
	if !slices.Contains(opts.changedFiles, suitesManifestPath) {
		return nil, nil
	}
	base, err := p.baseManifest(ctx, opts.pr.BaseSHA)
	if err != nil {
		return nil, err
	}
	return editedSuites(base, m), nil
}

func (p pullPlanner) baseManifest(ctx context.Context, sha string) (*Manifest, error) {
	if !baseCommitFormat.MatchString(sha) {
		return nil, fmt.Errorf("%w: %q", errNoBaseCommit, sha)
	}
	history := gitHistory{runner: p.runner, dir: p.dir}
	if err := history.Fetch(ctx, sha); err != nil {
		return nil, fmt.Errorf("fetch %s: %w", sha, err)
	}
	data, err := history.Show(ctx, sha, suitesManifestPath)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", suitesManifestPath, sha, err)
	}
	return ParseManifest([]byte(data))
}

// suiteKey identifies a suite across two versions of the manifest.
func suiteKey(s Suite) string {
	return s.Group + "/" + s.Runner + "/" + s.Label
}

// editedSuites compares resolved suites, so a change to a group default or to
// a suite's own packages, timeouts, runner or setup all count as an edit.
func editedSuites(base, head *Manifest) map[string]bool {
	before := make(map[string]Suite, len(base.E2E.Suites))
	for _, s := range base.E2E.Suites {
		before[suiteKey(s)] = withSortedPaths(s)
	}
	edited := map[string]bool{}
	for _, s := range head.E2E.Suites {
		if old, ok := before[suiteKey(s)]; !ok || !reflect.DeepEqual(old, withSortedPaths(s)) {
			edited[suiteKey(s)] = true
		}
	}
	return edited
}

// withSortedPaths makes the order of a suite's path globs irrelevant: they are
// a set, and reordering them changes nothing a suite runs.
func withSortedPaths(s Suite) Suite {
	s.Paths = slices.Sorted(slices.Values(s.Paths))
	return s
}
