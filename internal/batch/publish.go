package batch

import (
	"context"
	"errors"
	"fmt"
	"os"
)

type Publisher struct {
	Store Store
	Forge Forge

	git hostGit
}

type Proposal struct {
	Title string
	Body  string
}

type Published struct {
	URL    string
	Branch string
}

func (p Publisher) Publishable(repo *Repo, includeFailedTests bool) bool {
	if repo.Status == StatusChanged {
		return repo.PullRequest == nil || (repo.PullRequest.URL == "" && p.Forge.Supports(repo.URL))
	}
	return includeFailedTests && repo.Status == StatusTestsFailed && repo.Files > 0
}

func (p Publisher) Diff(ctx context.Context, b *Batch, repo *Repo) (string, error) {
	if repo.Tree == "" {
		return "", nil
	}
	diff, err := p.git.diff(ctx, repo, p.Store.repoPaths(b.Name, repo))
	return Printable(diff), err
}

func (p Publisher) Publish(
	ctx context.Context, b *Batch, repo *Repo, proposal Proposal,
) (Published, error) {
	published, err := p.publish(ctx, b, repo, proposal)
	repo.Error = ""
	if err != nil {
		repo.Error = err.Error()
	}
	return published, errors.Join(err, p.Store.Save(b))
}

func (p Publisher) publish(
	ctx context.Context, b *Batch, repo *Repo, proposal Proposal,
) (Published, error) {
	paths := p.Store.repoPaths(b.Name, repo)
	if _, err := os.Stat(paths.bare); err != nil {
		return Published{}, fmt.Errorf("the batch copy of %s is missing: %w", repo.URL, err)
	}
	if repo.PullRequest == nil {
		head, err := p.git.commit(ctx, repo, paths, proposal.message())
		if err != nil {
			return Published{}, fmt.Errorf("commit: %w", err)
		}
		repo.PullRequest = &PullRequest{Branch: "devsy/" + b.Name, Head: head}
		if err := p.Store.Save(b); err != nil {
			return Published{}, err
		}
	}
	published := Published{Branch: repo.PullRequest.Branch}
	if err := p.git.push(ctx, repo, paths); err != nil {
		repo.PullRequest = nil
		return published, fmt.Errorf("push: %w", err)
	}
	url, err := p.openPullRequest(ctx, repo, proposal)
	if err != nil {
		return published, fmt.Errorf("open pull request: %w", err)
	}
	repo.PullRequest.URL, repo.Status = url, StatusPublished
	published.URL = url
	return published, nil
}

func (p Publisher) openPullRequest(
	ctx context.Context, repo *Repo, proposal Proposal,
) (string, error) {
	if !p.Forge.Supports(repo.URL) {
		return "", nil
	}
	existing, err := p.Forge.Find(ctx, repo.URL, repo.PullRequest.Branch)
	if err != nil || existing != "" {
		return existing, err
	}
	return p.Forge.Create(ctx, NewPullRequest{
		Repo:  repo.URL,
		Base:  repo.BaseBranch,
		Head:  repo.PullRequest.Branch,
		Title: proposal.Title,
		Body:  proposal.Body,
	})
}

func (p Proposal) message() string {
	if p.Body == "" {
		return p.Title
	}
	return p.Title + "\n\n" + p.Body
}
