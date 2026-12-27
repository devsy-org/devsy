package goal

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
	gitpkg "github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/trust"
)

var (
	workspaceName    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	commandTransport = regexp.MustCompile(`^[a-zA-Z0-9+.-]+::`)
)

type address struct {
	gitpkg.GitInfo
	auth *url.Userinfo
}

func unsafeSource(value string) bool {
	after := strings.TrimPrefix(value, "git:")
	return strings.HasPrefix(strings.TrimSpace(after), "-") ||
		commandTransport.MatchString(value) ||
		commandTransport.MatchString(after) ||
		strings.ContainsAny(value, "\r\n\x00")
}

func parseAddress(value string) (address, error) {
	if unsafeSource(value) {
		return address{}, errors.New("unsafe Git address")
	}
	info := gitpkg.NormalizeRepository(value)
	u, err := repositoryURL(info.Repository)
	if err != nil {
		return address{}, err
	}
	var auth *url.Userinfo
	if u.Scheme == "https" || u.Scheme == "http" {
		auth, u.User = u.User, nil
	}
	if !strings.HasPrefix(info.Repository, "git@") {
		info.Repository = u.String()
	}
	return address{GitInfo: *info, auth: auth}, nil
}

func repositoryURL(value string) (*url.URL, error) {
	if strings.HasPrefix(value, "git@") {
		var err error
		value, err = scpURL(value)
		if err != nil {
			return nil, err
		}
	}
	u, err := url.Parse(value)
	if err != nil || !validURLPath(u, value) {
		return nil, errors.New(
			"invalid Git address (use the repository URL without a query or fragment)",
		)
	}
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "file" {
		if err := checkFileURL(u); err != nil {
			return nil, err
		}
		u.Host = ""
		return u, nil
	}
	return u, checkNetworkURL(u)
}

func validURLPath(u *url.URL, raw string) bool {
	return u.Path != "" && !strings.ContainsAny(raw, "?#") &&
		!strings.ContainsAny(u.Path, "\r\n\x00")
}

func checkFileURL(u *url.URL) error {
	if !filepath.IsAbs(filepath.FromSlash(u.Path)) || u.User != nil ||
		(u.Host != "" && u.Host != "localhost") {
		return errors.New("a file Git address needs an absolute local path")
	}
	return nil
}

func checkNetworkURL(u *url.URL) error {
	if host := u.Hostname(); host == "" || strings.HasPrefix(host, "-") {
		return errors.New("a Git address needs a host")
	}
	switch u.Scheme {
	case "ssh", "git", "http", "https":
		return checkURLAuth(u)
	default:
		return errors.New("unsupported Git transport")
	}
}

func checkURLAuth(u *url.URL) error {
	if _, hasPassword := u.User.Password(); u.Scheme == "ssh" && hasPassword {
		return errors.New("use SSH keys instead of passwords in Git addresses")
	}
	if u.Scheme == "git" && u.User != nil {
		return errors.New("the git transport does not support credentials")
	}
	return nil
}

func scpURL(value string) (string, error) {
	host, remotePath, found := strings.Cut(strings.TrimPrefix(value, "git@"), ":")
	if !found || host == "" || remotePath == "" || strings.HasPrefix(remotePath, ":") ||
		strings.ContainsAny(host, "/@") {
		return "", errors.New("invalid Git SSH address")
	}
	return "ssh://git@" + host + "/" + strings.TrimPrefix(remotePath, "/"), nil
}

func (p *prepared) loadSource(ctx context.Context) error {
	value := p.task.Source
	if unsafeSource(value) {
		return errors.New(
			"unsafe --source: option-like addresses and command transports are not allowed",
		)
	}
	if addressShaped(value) {
		return p.gitSource(ctx, value)
	}
	if _, err := os.Stat(value); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return errors.New("cannot inspect --source as a local path")
		}
		return p.localSource(ctx)
	}
	if workspaceName.MatchString(value) {
		return p.workspaceSource(ctx, value)
	}
	return p.gitSource(ctx, value)
}

func addressShaped(value string) bool {
	authority, _, _ := strings.Cut(value, "/")
	return strings.Contains(value, "://") || strings.HasPrefix(value, "git:") ||
		(!filepath.IsAbs(value) && strings.Contains(authority, "@"))
}

func (p *prepared) localSource(ctx context.Context) error {
	source, err := filepath.Abs(p.task.Source)
	if err != nil {
		return err
	}
	p.task.Source = source
	if p.recovering {
		return nil
	}
	if p.task.Base == "" {
		p.task.Base, err = git(ctx, source, "symbolic-ref", "--short", "HEAD")
		if err != nil {
			return errors.New("name the branch to start from with --base")
		}
	}
	p.baseCommit, err = git(
		ctx,
		source,
		"rev-parse",
		"--verify",
		"--end-of-options",
		p.task.Base+"^{commit}",
	)
	return err
}

func (p *prepared) useRepository(ctx context.Context, origin string) error {
	repo, err := openRepository(ctx, p.stateDir, origin)
	if err != nil {
		return err
	}
	p.task.Source, p.origin = repo, origin
	return nil
}

func (p *prepared) gitSource(ctx context.Context, value string) error {
	a, err := parseAddress(value)
	if err != nil {
		return err
	}
	if err := p.checkRemoteDelivery(a); err != nil {
		return err
	}
	if err := p.requireWorkspaces(); err != nil {
		return err
	}
	source := a.Repository
	if a.PR != "" {
		source += "@" + a.PR
	}
	p.trustSource = trust.KeyFor(source)
	if err := p.useRepository(ctx, originKey(a.Repository)); err != nil {
		return err
	}
	return p.fetchBase(ctx, a)
}

func (p *prepared) fetchBase(ctx context.Context, a address) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	r, err := newRemote(ctx, a, p.task.Source)
	if err != nil {
		return err
	}
	if p.recovering || p.task.Deliver == DeliverMerge {
		p.remote = r
	} else {
		defer r.close()
	}
	if p.recovering {
		return nil
	}
	branch, commit, err := r.fetch(ctx, p.task.Base, p.baseRef())
	if err != nil {
		return err
	}
	p.task.Base, p.baseCommit = branch, commit
	r.ref = headsPrefix + branch
	return p.useSubpath(ctx, a.SubPath)
}

func (p prepared) checkRemoteDelivery(a address) error {
	pinned := a.Commit != "" || a.PR != ""
	if pinned && p.task.Base != "" {
		return errors.New("use either --base or a commit or pull request in the Git address")
	}
	if p.task.Deliver != DeliverMerge {
		return nil
	}
	if pinned {
		return errors.New("--deliver merge needs a Git branch, not a pinned commit or pull request")
	}
	if p.task.ReleaseUnasked {
		return errors.New(
			"--deliver merge for a Git address requires --answer release; remove --release-without-asking",
		)
	}
	return nil
}

func (p *prepared) useSubpath(ctx context.Context, subpath string) error {
	if subpath == "" {
		return nil
	}
	subpath = path.Clean(strings.TrimPrefix(subpath, "/"))
	if subpath == "." || subpath == ".." || strings.HasPrefix(subpath, "../") {
		return errors.New("the Git subfolder must be inside the repository")
	}
	kind, _ := git(ctx, p.task.Source, "cat-file", "-t", p.baseCommit+":"+subpath)
	if kind != "tree" {
		return errors.New("the Git subfolder does not exist at the base commit")
	}
	p.task.subpath = subpath + "/"
	return nil
}

func (p prepared) baseRef() string { return "refs/devsy/bases/" + p.task.ID }

func (p *prepared) workspaceSource(ctx context.Context, name string) error {
	if p.task.Deliver == DeliverMerge {
		return errors.New(
			"--deliver merge is not supported for a workspace source; use --deliver branch",
		)
	}
	if p.task.Base != "" {
		return errors.New("a workspace source starts from its checked-out commit; omit --base")
	}
	if err := p.requireWorkspaces(); err != nil {
		return err
	}
	ws := p.opts.SourceWorkspace
	if ws.Exec == nil {
		return errors.New("a workspace source needs a Devsy workspace connection")
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	repo, origin, err := ws.Repository(ctx, p.stateDir, name)
	if err != nil {
		return err
	}
	commit, err := ws.head(ctx, repo, name)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(
		p.opts.Progress,
		"Using the commit checked out in workspace %s. Uncommitted changes are not included.\n",
		name,
	)
	p.task.Source, p.task.Base, p.baseCommit, p.origin = repo, "HEAD", commit, origin
	p.trustSource, p.trustErr = ws.trustKey(name)
	_, err = git(ctx, repo, gitUpdateRef, p.baseRef(), commit)
	return err
}

func (p prepared) requireWorkspaces() error {
	if !p.recovering && (p.task.Workspace == nil || p.task.Workspace.AgentsOnHost) {
		return errors.New(
			"remote Git addresses and workspace sources require generated workspaces; omit --on-this-machine",
		)
	}
	return nil
}

func hostCommands(contract Contract) string {
	if contract.Deploy != nil {
		return "deploy commands"
	}
	return liveCommands(contract.Checks)
}

func liveCommands(checks []Check) string {
	if slices.ContainsFunc(checks, func(check Check) bool {
		return (check.Stage == "" || check.Stage == StageLive) && check.Run != ""
	}) {
		return "live check commands"
	}
	return ""
}

func (l *loop) requireHostTrust(commands string) error {
	if l.origin == "" || commands == "" {
		return nil
	}
	if l.trustErr != nil {
		return fmt.Errorf("this source has %s that run on the host, and Devsy could not "+
			"tell whether you trust it: %w", commands, l.trustErr)
	}
	store, err := trust.Open()
	if err != nil {
		return err
	}
	trusted, err := store.ContainsExplicit(l.trustSource)
	if err != nil || trusted {
		return err
	}
	command := "devsy trust add <workspace-source>"
	if l.trustSource != "" {
		command = "devsy trust add " + quote(l.trustSource)
	}
	return fmt.Errorf("this source has %s that run on the host; if you trust the source, run `%s`",
		commands, command)
}

func workspaceCommit(refs string) (string, error) {
	for line := range strings.SplitSeq(refs, "\n") {
		commit, ref, _ := strings.Cut(line, " ")
		if ref == "HEAD" && batch.IsObject(commit) {
			return commit, nil
		}
	}
	return "", errors.New("the workspace did not send its checked-out commit")
}
