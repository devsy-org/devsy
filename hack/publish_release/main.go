package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	tagPattern = regexp.MustCompile(
		`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(alpha|beta|rc)\.\d+)?$`,
	)
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

var (
	errTag      = errors.New("tag must look like v1.2.3 or v1.2.3-beta.1")
	errCommit   = errors.New("commit must be a full 40 character SHA")
	errNotes    = errors.New("release notes are empty")
	errMissing  = errors.New("commit is not in the repository")
	errNoChecks = errors.New("CI Success has not passed on the commit")
	errExists   = errors.New("tag or release already exists")
)

type ghRunner func(ctx context.Context, args ...string) (string, error)

type release struct {
	repo       string
	tag        string
	commit     string
	notes      string
	skipChecks bool
	tempDir    string
	gh         ghRunner
}

func main() {
	r := release{
		repo:       os.Getenv("REPO"),
		tag:        os.Getenv("TAG"),
		commit:     os.Getenv("COMMIT"),
		notes:      os.Getenv("NOTES"),
		skipChecks: os.Getenv("SKIP_CHECKS") == "true",
		tempDir:    os.Getenv("RUNNER_TEMP"),
		gh:         runGH,
	}
	if err := r.publish(context.Background()); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "::error::%v\n", err)
		os.Exit(1)
	}
}

func runGH(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gh %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

func (r release) publish(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	if err := r.checkCommit(ctx); err != nil {
		return err
	}
	if err := r.checkUnused(ctx); err != nil {
		return err
	}
	if err := r.create(ctx); err != nil {
		return err
	}
	_, err := r.gh(ctx, "workflow", "run", "release.yml",
		"--repo", r.repo, "--ref", r.tag, "-f", "tag="+r.tag)
	if err != nil {
		return fmt.Errorf(
			"%s was created but its build did not start, run: "+
				"gh workflow run release.yml --ref %s -f tag=%s: %w",
			r.tag, r.tag, r.tag, err,
		)
	}
	return nil
}

func (r release) validate() error {
	switch {
	case !tagPattern.MatchString(r.tag):
		return errTag
	case !commitPattern.MatchString(r.commit):
		return errCommit
	case strings.TrimSpace(r.notes) == "":
		return errNotes
	}
	return nil
}

func (r release) checkCommit(ctx context.Context) error {
	if _, err := r.gh(ctx, "api", "repos/"+r.repo+"/commits/"+r.commit, "--silent"); err != nil {
		return fmt.Errorf("%w: %s: %w", errMissing, r.commit, err)
	}
	if r.skipChecks {
		return nil
	}
	passed, err := r.gh(ctx, "api",
		"repos/"+r.repo+"/commits/"+r.commit+"/check-runs?check_name=CI%20Success&filter=latest",
		"--jq", `[.check_runs[] | select(.conclusion == "success")] | length`)
	if err != nil {
		return err
	}
	if n := strings.TrimSpace(passed); n == "" || n == "0" {
		return fmt.Errorf("%w: %s", errNoChecks, r.commit)
	}
	return nil
}

func (r release) checkUnused(ctx context.Context) error {
	refs, err := r.gh(ctx, "api", "repos/"+r.repo+"/git/matching-refs/tags/"+r.tag,
		"--jq", ".[].ref")
	if err != nil {
		return err
	}
	releases, err := r.gh(ctx, "api", "--paginate", "repos/"+r.repo+"/releases?per_page=100",
		"--jq", ".[].tag_name")
	if err != nil {
		return err
	}
	if slices.Contains(strings.Fields(refs), "refs/tags/"+r.tag) ||
		slices.Contains(strings.Fields(releases), r.tag) {
		return fmt.Errorf("%w: %s", errExists, r.tag)
	}
	return nil
}

func (r release) create(ctx context.Context) error {
	notes := filepath.Join(r.tempDir, "notes.md")
	if err := os.WriteFile(notes, []byte(r.notes+"\n"), 0o600); err != nil {
		return err
	}
	_, err := r.gh(ctx, "release", "create", r.tag, "--repo", r.repo,
		"--target", r.commit, "--title", r.tag, "--notes-file", notes,
		"--prerelease", "--latest=false")
	return err
}
