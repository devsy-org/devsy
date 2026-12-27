package goal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
	gitpkg "github.com/devsy-org/devsy/internal/git"
)

var errRemoteMoved = errors.New("the remote base moved")

type remoteBase struct {
	address address
	repo    string
	cache   string
	ref     string
}

func newRemote(ctx context.Context, a address, cache string) (*remoteBase, error) {
	repo, err := os.MkdirTemp("", "devsy-goal-transport-")
	if err != nil {
		return nil, err
	}
	r := &remoteBase{address: a, repo: repo, cache: cache}
	if _, err := isolatedGit(
		ctx,
		repo,
		nil,
		"init",
		"--bare",
		"--quiet",
		"--template=",
	); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r remoteBase) close() { _ = os.RemoveAll(r.repo) }

func (r remoteBase) objectEnv() []string {
	return []string{"GIT_OBJECT_DIRECTORY=" + filepath.Join(r.cache, "objects")}
}

func (r remoteBase) command(ctx context.Context, args ...string) (string, error) {
	env := append(r.objectEnv(), gitpkg.GetDefaultExtraEnv(true)...)
	env = append(env, "GIT_ALLOW_PROTOCOL=file:git:http:https:ssh")
	if auth := r.address.auth; auth != nil {
		password, _ := auth.Password()
		key, value := gitpkg.HTTPBasicConfig(r.address.Repository, auth.Username(), password)
		env = gitpkg.AppendGitConfigWithEnviron(env, nil, key, value)
	}
	return gitTransport(ctx, r.repo, env, args...)
}

func (r remoteBase) selection(ctx context.Context, base string) (string, error) {
	switch {
	case base != "":
		return headsPrefix + strings.TrimPrefix(base, headsPrefix), nil
	case r.address.Commit != "":
		if !batch.IsObject(r.address.Commit) {
			return "", errors.New("use a full commit ID in the Git address")
		}
		return r.address.Commit, nil
	case r.address.PR != "":
		return "refs/" + r.address.PR, nil
	case r.address.Branch != "":
		return headsPrefix + strings.TrimPrefix(r.address.Branch, headsPrefix), nil
	default:
		return r.defaultRef(ctx)
	}
}

func (r remoteBase) defaultRef(ctx context.Context) (string, error) {
	out, err := r.command(ctx, "ls-remote", "--symref", "--", r.address.Repository, "HEAD")
	if err != nil {
		return "", fmt.Errorf("read the remote default branch: %w", err)
	}
	for line := range strings.SplitSeq(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: "+headsPrefix); ok {
			return headsPrefix + strings.TrimSuffix(ref, "\tHEAD"), nil
		}
	}
	return "", errors.New("the remote has no default branch; name a branch with --base")
}

func (r remoteBase) fetch(
	ctx context.Context,
	base, destination string,
) (branch, commit string, err error) {
	ref, err := r.selection(ctx, base)
	if err != nil {
		return "", "", err
	}
	if !batch.IsObject(ref) {
		if _, err := isolatedGit(ctx, r.repo, nil, "check-ref-format", ref); err != nil {
			return "", "", errors.New("invalid Git base ref")
		}
	}
	if _, err := r.command(
		ctx,
		"fetch",
		"--quiet",
		"--no-tags",
		"--no-write-fetch-head",
		"--no-auto-maintenance",
		"--no-recurse-submodules",
		"--",
		r.address.Repository,
		"+"+ref+":"+destination,
	); err != nil {
		return "", "", fmt.Errorf("fetch the current Git base: %w", err)
	}
	commit, err = isolatedGit(
		ctx,
		r.repo,
		r.objectEnv(),
		"rev-parse",
		"--verify",
		destination+"^{commit}",
	)
	if err != nil {
		return "", "", err
	}
	_, err = isolatedGit(ctx, r.cache, nil, gitUpdateRef, destination, commit)
	return strings.TrimPrefix(ref, headsPrefix), commit, err
}

func (r remoteBase) tip(ctx context.Context, ref string) (string, error) {
	out, err := r.command(ctx, "ls-remote", "--refs", "--", r.address.Repository, ref)
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(out, "\n") {
		if commit, name, _ := strings.Cut(line, "\t"); name == ref && batch.IsObject(commit) {
			return commit, nil
		}
	}
	return "", nil
}

func (r remoteBase) move(ctx context.Context, to, from string) error {
	out, err := r.command(ctx, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no",
		"--force-with-lease="+r.ref+":"+from, "--", r.address.Repository, to+":"+r.ref)
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "=\t") ||
			(strings.HasPrefix(line, "!\t") && strings.HasSuffix(line, "\t[rejected] (stale info)")) {
			return errRemoteMoved
		}
	}
	return err
}
