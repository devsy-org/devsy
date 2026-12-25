package imagebuild

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/git"
)

type Source struct {
	Repo, Ref, Local string
}

type Checkout struct {
	Dir, Commit string
}

var checkoutName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

type origin struct {
	repo, ref, from, protocols string
}

func (s Source) Clone(ctx context.Context, parent string, log io.Writer) (Checkout, error) {
	source, err := s.origin()
	if err != nil {
		return Checkout{}, err
	}
	dir := filepath.Join(parent, repoName(source.repo))
	clone := gitRunner{protocols: source.protocols, log: log}
	err = clone.run(ctx, "", "clone", "--no-hardlinks", "--no-checkout", "--", source.from, dir)
	if err != nil {
		return Checkout{}, fmt.Errorf("clone spec.source: %w", err)
	}
	commit, err := clone.resolve(ctx, dir, source.ref)
	if err != nil {
		return Checkout{}, err
	}
	steps := [][]string{
		{"checkout", "--quiet", "--detach", commit},
		{"remote", "set-url", "origin", source.repo},
	}
	if s.Local == "" {
		steps = append(steps, []string{"submodule", "update", "--init", "--recursive"})
	}
	for _, step := range steps {
		if err := clone.run(ctx, dir, step...); err != nil {
			return Checkout{}, fmt.Errorf("prepare checkout: %w", err)
		}
	}
	return Checkout{Dir: dir, Commit: commit}, nil
}

func (s Source) RequestedRef() string {
	info := git.NormalizeRepository(s.Repo)
	return cmp.Or(s.Ref, info.Commit, info.Branch, "HEAD")
}

func (s Source) origin() (origin, error) {
	info := git.NormalizeRepository(s.Repo)
	o := origin{
		repo: info.Repository, ref: cmp.Or(s.Ref, info.Commit, info.Branch),
		from: info.Repository, protocols: "https:ssh",
	}
	if info.PR != "" || info.SubPath != "" || strings.HasPrefix(o.ref, "-") {
		return o, errors.New("spec.source must name a repository and a branch, tag or commit")
	}
	if s.Local == "" {
		return o, nil
	}
	local, err := filepath.Abs(s.Local)
	o.from, o.protocols = local, "file"
	return o, err
}

func repoName(repo string) string {
	name := strings.TrimSuffix(path.Base(strings.TrimRight(repo, "/")), ".git")
	if _, after, found := strings.Cut(name, ":"); found {
		name = after
	}
	if !checkoutName.MatchString(name) {
		return "workspace"
	}
	return name
}

type gitRunner struct {
	protocols string
	log       io.Writer
}

func (g gitRunner) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- fixed binary.
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "GIT_DIR" || key == "GIT_WORK_TREE" || key == "GIT_INDEX_FILE"
	})
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL="+g.protocols, "GIT_TERMINAL_PROMPT=0")
	cmd.Stderr = g.log
	return cmd
}

func (g gitRunner) run(ctx context.Context, dir string, args ...string) error {
	return g.command(ctx, dir, args...).Run()
}

func (g gitRunner) resolve(ctx context.Context, dir, ref string) (string, error) {
	candidates := []string{"HEAD"}
	if ref != "" {
		candidates = []string{"refs/remotes/origin/" + ref, "refs/tags/" + ref, ref}
	}
	for _, candidate := range candidates {
		cmd := g.command(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options",
			candidate+"^{commit}")
		cmd.Stderr = nil
		if out, err := cmd.Output(); err == nil {
			return strings.TrimSpace(string(out)), nil
		}
	}
	return "", errors.New("spec.source.ref was not found in the repository")
}
