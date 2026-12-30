package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/goal"
)

const (
	bundleTimeout = 15 * time.Minute
	branchRefs    = "refs/heads/"
)

type receiver struct {
	repo string
}

func findReceiver(ctx context.Context, source string) (*receiver, error) {
	explicit := source != ""
	if !explicit {
		source = "."
	}
	repo := batch.GitCall{Dir: source}
	if top, err := batch.GitOutput(ctx, repo, "rev-parse", "--show-toplevel"); err == nil {
		return &receiver{repo: top}, nil
	}
	if bare, _ := batch.GitOutput(ctx, repo, "rev-parse", "--is-bare-repository"); bare == "true" {
		dir, err := batch.GitOutput(ctx, repo, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return nil, err
		}
		return &receiver{repo: dir}, nil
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
	_, err := r.git(ctx, "cat-file", "-e", commit+"^{commit}")
	return err == nil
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

func (c *client) bundle(ctx context.Context, target [2]string, have string, out io.Writer) error {
	request := call{workspace: target[0], args: []string{"bundle"}}
	if have != "" {
		request.args = append(request.args, "--have", have)
	}
	request.args = append(request.args, target[1])
	return c.raw(ctx, request, out)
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
	ctx, cancel := context.WithTimeout(ctx, bundleTimeout)
	defer cancel()
	haves := []string{""}
	if to.reaches(ctx, state.BaseHead) {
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
	var err error
	for _, have := range haves {
		if _, err = goal.ReceiveBundle(ctx, to.repo, func(out io.Writer) error {
			return c.bundle(ctx, target, have, out)
		}); err == nil {
			return nil
		}
	}
	return err
}

func (c *client) receiver(
	ctx context.Context,
	target *[2]string,
	branch, source string,
) (*receiver, error) {
	if branch == "" {
		return nil, nil //nolint:nilnil // without a branch nothing is brought over
	}
	current, err := c.keepTask(ctx, *target)
	if err != nil {
		return nil, err
	}
	target[1] = current.Name
	to, err := c.destination(ctx, target[0], source, current.BaseHead)
	if err != nil {
		return nil, err
	}
	if err := to.free(ctx, branch, current); err != nil {
		return nil, err
	}
	return to, nil
}

func (c *client) keepTask(ctx context.Context, target [2]string) (*agenttask.State, error) {
	if target[1] != "" {
		return c.named(ctx, target[0], "status", target[1])
	}
	tasks, err := c.list(ctx, target[0])
	if err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("%w: none was started in this workspace", agenttask.ErrNotFound)
	}
	return tasks[0], nil
}

func (c *client) destination(ctx context.Context, ws, source, base string) (*receiver, error) {
	to, err := findReceiver(ctx, source)
	if err != nil || source != "" || (to != nil && to.reaches(ctx, base)) {
		return to, err
	}
	state, err := goal.StateDir()
	if err != nil {
		return nil, err
	}
	access := goal.WorkspaceAccess{Context: c.context, Exec: c.workspaces.Exec}
	repo, _, err := access.Repository(ctx, state, ws)
	if err != nil {
		return nil, err
	}
	return &receiver{repo: repo}, nil
}

func (c *client) keep(ctx context.Context, target [2]string, branch, source string) error {
	view, err := c.kept(ctx, KeepRequest{
		Workspace: target[0], Name: target[1], Branch: branch, Source: source,
	})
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

func (c *client) kept(ctx context.Context, in KeepRequest) (View, error) {
	target := [2]string{in.Workspace, in.Name}
	view := View{Workspace: in.Workspace}
	to, err := c.receiver(ctx, &target, in.Branch, in.Source)
	if err != nil {
		return view, err
	}
	request := []string{"keep"}
	if in.Branch != "" {
		request = append(request, "--branch", in.Branch)
	}
	if in.ReviewID != "" {
		request = append(request, "--review-id="+in.ReviewID)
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
	if branch == "" || to == nil {
		return "", nil
	}
	repo, err := c.deliver(ctx, ws, state, to)
	if err != nil || repo == "" {
		return "", err
	}
	_, _ = fmt.Fprintf(os.Stderr, "Branch %s is in %s; nothing was checked out.\n", branch, repo)
	if state.BaseHead != "" {
		_, _ = fmt.Fprintln(os.Stderr, "To add it to a tested shared branch:")
		_, _ = fmt.Fprintln(os.Stderr, "  "+goal.MergeCommand(repo, branch, state.BaseHead))
	}
	return repo, nil
}
