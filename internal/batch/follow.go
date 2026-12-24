package batch

import (
	"context"
	"errors"
)

type Followed struct {
	Repo  *Repo
	State PullRequestState
	Err   error
}

func (f Followed) Blocker() string {
	if f.Err != nil {
		return f.Err.Error()
	}
	rules := []struct {
		blocked bool
		reason  string
	}{
		{f.State.State != pullRequestOpen, "not open"},
		{f.State.Head != f.Repo.PullRequest.Head, "the branch changed since Devsy pushed it"},
		{f.State.Draft, "draft"},
		{f.State.Mergeable != "MERGEABLE", "not mergeable yet"},
		{f.State.Review == "CHANGES_REQUESTED", "changes requested"},
		{f.State.Review == "REVIEW_REQUIRED", "waiting for review"},
		{f.State.Checks == ChecksFailing, "checks failing"},
		{f.State.Checks == ChecksPending, "checks pending"},
	}
	for _, rule := range rules {
		if rule.blocked {
			return rule.reason
		}
	}
	return ""
}

func (p Publisher) Follow(ctx context.Context, b *Batch) ([]Followed, error) {
	var followed []Followed
	for _, repo := range b.Repos {
		if repo.PullRequest == nil || repo.PullRequest.URL == "" {
			continue
		}
		state, err := p.Forge.View(ctx, repo.PullRequest.URL)
		if err == nil && state.State == pullRequestMerged {
			repo.Status = StatusMerged
		}
		followed = append(followed, Followed{Repo: repo, State: state, Err: err})
	}
	return followed, errors.Join(ctx.Err(), p.Store.Save(b))
}

func (p Publisher) Merge(ctx context.Context, b *Batch, followed Followed, method string) error {
	if blocker := followed.Blocker(); blocker != "" {
		return errors.New(blocker)
	}
	repo := followed.Repo
	err := p.Forge.Merge(ctx, repo.PullRequest.URL, MergeOptions{
		Method: method, Head: repo.PullRequest.Head,
	})
	if err != nil {
		return err
	}
	repo.Status = StatusMerged
	return p.Store.Save(b)
}
