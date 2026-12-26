package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
)

const (
	maxBundleBytes = 2 << 30
	bundleTimeout  = 15 * time.Minute
	branchRefs     = "refs/heads/"
)

var errBundleTooLarge = errors.New("the result is larger than 2 GiB and was not brought over")

type receiver struct {
	repo     string
	explicit bool
}

func findReceiver(ctx context.Context, source string) (*receiver, error) {
	explicit := source != ""
	if !explicit {
		source = "."
	}
	top, err := batch.GitOutput(ctx, batch.GitCall{Dir: source}, "rev-parse", "--show-toplevel")
	if err == nil {
		return &receiver{repo: strings.TrimSpace(top), explicit: explicit}, nil
	}
	if explicit {
		return nil, fmt.Errorf("%s is not a git repository", source)
	}
	return nil, nil //nolint:nilnil // no repository here is a valid answer
}

func (r *receiver) git(ctx context.Context, args ...string) (string, error) {
	out, err := batch.GitOutput(ctx, batch.GitCall{Dir: r.repo}, args...)
	return strings.TrimSpace(out), err
}

func (r *receiver) tip(ctx context.Context, branch string) string {
	tip, err := r.git(ctx, "rev-parse", "--verify", "--quiet", branchRefs+branch)
	if err != nil {
		return ""
	}
	return tip
}

func (r *receiver) reaches(ctx context.Context, commit string) bool {
	if commit == "" {
		return false
	}
	refs, err := r.git(ctx, "for-each-ref", "--count=1", "--contains", commit)
	return err == nil && refs != ""
}

func (r *receiver) free(ctx context.Context, branch string, state *agenttask.State) error {
	if _, err := r.git(ctx, "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	tip := r.tip(ctx, branch)
	if tip == "" ||
		(state != nil && state.Kept && state.KeptBranch == branch && state.KeptCommit == tip) {
		return nil
	}
	return fmt.Errorf(
		"branch %s already exists in %s and was left as it is; choose another name with %s",
		branch, r.repo, names.Flag(names.Branch),
	)
}

type limitedWriter struct {
	out  io.Writer
	left int64
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.left {
		return 0, errBundleTooLarge
	}
	w.left -= int64(len(p))
	return w.out.Write(p)
}

func (c *client) bundle(ctx context.Context, target [2]string, have, path string) error {
	file, err := os.OpenFile( //nolint:gosec // G304: our own temporary file
		path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600,
	)
	if err != nil {
		return err
	}
	request := call{workspace: target[0], args: []string{"bundle"}}
	if have != "" {
		request.args = append(request.args, "--have", have)
	}
	request.args = append(request.args, target[1])
	err = c.raw(ctx, request, &limitedWriter{out: file, left: maxBundleBytes})
	return errors.Join(err, file.Close())
}

func (c *client) deliver(
	ctx context.Context,
	ws string,
	state *agenttask.State,
	to *receiver,
) (string, error) {
	branch := state.KeptBranch
	if to.tip(ctx, branch) == state.KeptCommit {
		return to.repo, nil
	}
	related := to.reaches(ctx, state.BaseHead)
	if !related && !to.explicit {
		_, _ = fmt.Fprintf(os.Stderr,
			"Branch %s is inside workspace %s. %s does not hold the commit the task started from, "+
				"so nothing was brought here; name the repository with %s.\n",
			branch, ws, to.repo, names.Flag(names.Source))
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, bundleTimeout)
	defer cancel()
	haves := []string{""}
	if related {
		haves = []string{state.BaseHead, ""}
	}
	if err := c.fetch(ctx, [2]string{ws, state.Name}, haves, to); err != nil {
		return "", fmt.Errorf("bring branch %s to %s: %w", branch, to.repo, err)
	}
	if _, err := to.git(ctx, "cat-file", "-e", state.KeptCommit+"^{commit}"); err != nil {
		return "", fmt.Errorf("the workspace did not send the kept commit %s", state.KeptCommit)
	}
	if _, err := to.git(ctx, "update-ref", branchRefs+branch, state.KeptCommit, ""); err != nil {
		return "", fmt.Errorf("branch %s appeared in %s meanwhile and was left as it is: %w",
			branch, to.repo, err)
	}
	return to.repo, nil
}

func (c *client) fetch(ctx context.Context, target [2]string, haves []string, to *receiver) error {
	dir, err := os.MkdirTemp("", "devsy-agent-result-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "result.bundle")
	for _, have := range haves {
		if err = c.bundle(ctx, target, have, path); err != nil {
			continue
		}
		if _, err = to.git(ctx, "bundle", "unbundle", path); err == nil {
			return nil
		}
	}
	return err
}

func (c *client) receiver(
	ctx context.Context,
	target [2]string,
	branch, source string,
) (*receiver, error) {
	if branch == "" {
		return nil, nil //nolint:nilnil // without a branch nothing is brought over
	}
	to, err := findReceiver(ctx, source)
	if err != nil || to == nil {
		return nil, err
	}
	current, _ := c.named(ctx, target[0], "status", target[1])
	if err := to.free(ctx, branch, current); err != nil {
		return nil, err
	}
	return to, nil
}

func (c *client) keep(ctx context.Context, target [2]string, branch, source string) error {
	view, err := c.kept(ctx, target, branch, source)
	if err != nil {
		return err
	}
	isJSON, err := c.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(os.Stdout, view)
	}
	return c.print(os.Stdout, []View{view})
}

func (c *client) kept(
	ctx context.Context,
	target [2]string,
	branch, source string,
) (View, error) {
	view := View{Workspace: target[0]}
	to, err := c.receiver(ctx, target, branch, source)
	if err != nil {
		return view, err
	}
	request := []string{"keep"}
	if branch != "" {
		request = append(request, "--branch", branch)
	}
	if target[1] != "" {
		request = append(request, target[1])
	}
	reply, err := c.call(ctx, target[0], "", request...)
	if err != nil {
		return view, err
	}
	view.State = reply.State
	view.DeliveredTo, err = c.arrive(ctx, target[0], reply.State, to)
	return view, err
}

func (c *client) arrive(
	ctx context.Context,
	ws string,
	state *agenttask.State,
	to *receiver,
) (string, error) {
	branch := state.KeptBranch
	if branch == "" {
		return "", nil
	}
	if to == nil {
		_, _ = fmt.Fprintf(os.Stderr,
			"Branch %s is in the workspace's repository. This folder is not a git repository, "+
				"so nothing was brought here; name yours with %s.\n", branch, names.Flag(names.Source))
		return "", nil
	}
	repo, err := c.deliver(ctx, ws, state, to)
	if err != nil || repo == "" {
		return "", err
	}
	_, _ = fmt.Fprintf(os.Stderr,
		"Branch %s is in %s; nothing was checked out. To add it to a tested shared branch:\n"+
			"  devsy branch merge %s --into <shared branch>\n", branch, repo, branch)
	return repo, nil
}
