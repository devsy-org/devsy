package repro

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type gitDir struct {
	ctx  context.Context //nolint:containedctx // lives only for one checkout
	path string
}

func (d gitDir) run(args ...string) (string, error) {
	cmd := exec.CommandContext(d.ctx, "git", args...) //nolint:gosec // validated inputs
	cmd.Dir = d.path
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=https:http:ssh:git:file",
		"GIT_LFS_SKIP_SMUDGE=1",
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %s",
			args[0], err.Error(), Scrub(strings.TrimSpace(stderr.String())))
	}
	return strings.TrimSpace(string(out)), nil
}

func (d gitDir) fetch(ref string) (string, error) {
	_, shallowErr := d.run("fetch", "--quiet", "--depth", "1", "origin", ref)
	if shallowErr == nil {
		return "FETCH_HEAD", nil
	}
	if _, err := d.run("fetch", "--quiet", "--tags", "origin"); err != nil {
		return "", err
	}
	if _, err := d.run("rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return "", fmt.Errorf("ref %q not found: %w", ref, shallowErr)
	}
	return ref, nil
}

func Checkout(ctx context.Context, repository, ref, dir string) (string, error) {
	if ref == "" {
		ref = "HEAD"
	}
	git := gitDir{ctx: ctx, path: dir}
	if _, err := git.run("init", "--quiet"); err != nil {
		return "", err
	}
	if _, err := git.run("remote", "add", "origin", "--", repository); err != nil {
		return "", err
	}
	target, err := git.fetch(ref)
	if err != nil {
		return "", err
	}
	if _, err := git.run("checkout", "--quiet", "--detach", target+"^{commit}"); err != nil {
		return "", err
	}
	return git.run("rev-parse", "HEAD")
}
