package batch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	gitenv "github.com/devsy-org/devsy/internal/git"
)

type hostGit struct{}

type gitCall struct {
	dir    string
	env    []string
	stdout io.Writer
}

func (g hostGit) run(ctx context.Context, call gitCall, args ...string) error {
	base := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false"}
	if call.dir != "" {
		base = append(base, "-C", call.dir)
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...) //nolint:gosec // fixed binary
	cmd.Env = append(gitenv.WithoutLocationEnv(os.Environ()),
		"GIT_ALLOW_PROTOCOL=file:git:http:https:ssh",
		"GIT_TERMINAL_PROMPT=0",
	)
	cmd.Env = append(cmd.Env, call.env...)
	var stderr bytes.Buffer
	cmd.Stdout = call.stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return fmt.Errorf("git %s: %s: %s", args[0], exit, strings.TrimSpace(stderr.String()))
		}
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (g hostGit) output(ctx context.Context, call gitCall, args ...string) (string, error) {
	var out bytes.Buffer
	call.stdout = &out
	err := g.run(ctx, call, args...)
	return strings.TrimSpace(out.String()), err
}

func (g hostGit) prepare(ctx context.Context, repo *Repo, p paths) error {
	clone := []string{"clone", "--quiet", "--bare"}
	if repo.Ref != "" {
		clone = append(clone, "--branch", repo.Ref)
	}
	if err := g.run(ctx, gitCall{}, append(clone, "--", repo.URL, p.bare)...); err != nil {
		return err
	}
	base, err := g.output(ctx, gitCall{dir: p.bare}, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	branch := repo.Ref
	if branch == "" {
		branch, err = g.output(ctx, gitCall{dir: p.bare}, "symbolic-ref", "--short", "HEAD")
		if err != nil {
			return err
		}
	}
	repo.Base, repo.BaseBranch = base, branch
	return g.checkout(ctx, repo, p)
}

func (g hostGit) checkout(ctx context.Context, repo *Repo, p paths) error {
	clone := []string{"clone", "--quiet", "--no-hardlinks", "--", p.bare, p.checkout}
	if err := g.run(ctx, gitCall{}, clone...); err != nil {
		return err
	}
	if err := g.run(
		ctx,
		gitCall{dir: p.checkout},
		"checkout",
		"--quiet",
		"--detach",
		repo.Base,
	); err != nil {
		return err
	}
	return g.run(ctx, gitCall{dir: p.checkout}, "remote", "set-url", "origin", repo.URL)
}

func (g hostGit) applyPatch(ctx context.Context, repo *Repo, p paths) (string, error) {
	index := p.patch + ".index"
	defer func() { _ = os.Remove(index) }()
	call := gitCall{dir: p.bare, env: []string{"GIT_INDEX_FILE=" + index}}
	if err := g.run(ctx, call, "read-tree", repo.Base); err != nil {
		return "", err
	}
	err := g.run(ctx, call, "apply", "--cached", "--binary", "--whitespace=nowarn", p.patch)
	if err != nil {
		return "", err
	}
	return g.output(ctx, call, "write-tree")
}

func (g hostGit) stat(ctx context.Context, repo *Repo, p paths) error {
	out, err := g.output(ctx, gitCall{dir: p.bare},
		"diff", "--numstat", "--no-renames", repo.Base, repo.Tree)
	if err != nil {
		return err
	}
	repo.Files, repo.Insertions, repo.Deletions = 0, 0, 0
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		added, _ := strconv.Atoi(fields[0])
		removed, _ := strconv.Atoi(fields[1])
		repo.Files++
		repo.Insertions += added
		repo.Deletions += removed
	}
	return nil
}

func (g hostGit) diff(ctx context.Context, repo *Repo, p paths) (string, error) {
	return g.output(ctx, gitCall{dir: p.bare},
		"diff", "--stat", "--patch", "--no-color", "--no-ext-diff", "--no-textconv",
		repo.Base, repo.Tree)
}

func (g hostGit) commit(ctx context.Context, repo *Repo, p paths, message string) (string, error) {
	args := []string{"commit-tree", repo.Tree, "-p", repo.Base, "-m", message}
	sign, _ := g.output(ctx, gitCall{dir: p.bare}, "config", "--bool", "commit.gpgsign")
	if sign == "true" {
		args = append(args, "-S")
	}
	return g.output(ctx, gitCall{dir: p.bare}, args...)
}

func (g hostGit) push(ctx context.Context, repo *Repo, p paths) error {
	return g.run(ctx, gitCall{dir: p.bare}, "push", "--quiet", "--", repo.URL,
		repo.PullRequest.Head+":refs/heads/"+repo.PullRequest.Branch)
}
