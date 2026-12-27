package batch

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

type publishCmd struct {
	global        *flags.GlobalFlags
	proposal      batch.Proposal
	repos         []string
	yes           bool
	includeFailed bool
}

func newPublishCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &publishCmd{global: globalFlags}
	c := &cobra.Command{
		Use:   "publish <batch-name>",
		Short: "Show the diffs, ask, then push branches and open pull requests",
		Long: `Show the diffs, ask, then push branches and open pull requests.

Each repository gets the branch devsy/<batch-name>. Pull requests are opened
with the GitHub CLI (gh); for other hosts only the branch is pushed. Without a
terminal, nothing is pushed unless --yes is given.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(c.Context(), args[0])
		},
	}
	cliflags.Add(c,
		cliflags.String(&cmd.proposal.Title, names.Title, "",
			"Commit message and pull request title"),
		cliflags.String(&cmd.proposal.Body, names.Body, "", "Pull request description"),
		cliflags.StringArray(&cmd.repos, names.Repo, nil,
			"Publish only this repository URL (repeatable)"),
		cliflags.Bool(&cmd.includeFailed, names.IncludeFailedTests, false,
			"Also publish repositories whose tests failed"),
		cliflags.Bool(&cmd.yes, names.Yes, false, "Publish without asking"),
	)
	return c
}

func (cmd *publishCmd) run(ctx context.Context, name string) error {
	s, err := newSession(cmd.global)
	if err != nil {
		return err
	}
	b, unlock, err := s.open(name)
	if err != nil {
		return err
	}
	defer unlock()
	if cmd.proposal.Title == "" {
		cmd.proposal.Title = "chore: apply batch change " + b.Name
	}
	selected, err := cmd.selected(s.publisher(), b)
	if err != nil {
		return err
	}
	if len(selected) == 0 {
		_, _ = fmt.Fprintln(os.Stderr, "nothing to publish")
		return s.printBatch(os.Stdout, b)
	}
	err = cmd.publish(ctx, s.publisher(), b, selected)
	return errors.Join(err, s.printBatch(os.Stdout, b))
}

func (cmd *publishCmd) selected(p batch.Publisher, b *batch.Batch) ([]*batch.Repo, error) {
	wanted := map[string]bool{}
	for _, value := range cmd.repos {
		spec, err := batch.ParseRepo(value)
		if err != nil {
			return nil, err
		}
		wanted[spec.URL] = true
	}
	var selected []*batch.Repo
	for _, repo := range b.Repos {
		if len(cmd.repos) > 0 && !wanted[repo.URL] {
			continue
		}
		delete(wanted, repo.URL)
		if p.Publishable(repo, cmd.includeFailed) {
			selected = append(selected, repo)
		}
	}
	for url := range wanted {
		return nil, fmt.Errorf("batch %s has no repository %s", b.Name, url)
	}
	return selected, nil
}

func (cmd *publishCmd) publish(
	ctx context.Context, p batch.Publisher, b *batch.Batch, repos []*batch.Repo,
) error {
	review := &reviewer{publisher: p, batch: b, prompt: newPrompter(cmd.yes)}
	failed := 0
	for _, repo := range repos {
		approved, err := review.approve(ctx, repo)
		if err != nil {
			return err
		}
		if !approved {
			continue
		}
		published, err := p.Publish(ctx, b, repo, cmd.proposal)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", repo.URL, err)
			failed++
			continue
		}
		announce(repo, published)
	}
	if failed > 0 {
		return fmt.Errorf("%d repositories could not be published", failed)
	}
	return nil
}

type reviewer struct {
	publisher batch.Publisher
	batch     *batch.Batch
	prompt    *prompter
}

func (r *reviewer) approve(ctx context.Context, repo *batch.Repo) (bool, error) {
	diff, err := r.publisher.Diff(ctx, r.batch, repo)
	if err != nil {
		return false, err
	}
	shown := repoDiff{URL: repo.URL, Status: repo.Status, Diff: diff}
	if err := writeDiff(os.Stderr, shown); err != nil {
		return false, err
	}
	question := fmt.Sprintf("Push devsy/%s to %s", r.batch.Name, repo.URL)
	if r.publisher.Forge.Supports(repo.URL) {
		question += " and open a pull request into " + repo.BaseBranch
	}
	return r.prompt.confirm(ctx, question+"?")
}

func announce(repo *batch.Repo, published batch.Published) {
	if published.URL != "" {
		_, _ = fmt.Fprintf(os.Stderr, "%s: opened %s\n", repo.URL, published.URL)
		return
	}
	_, _ = fmt.Fprintf(os.Stderr, "%s: pushed %s; open the pull request on its host\n",
		repo.URL, published.Branch)
}
