package goal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/pkg/config"
)

const maxBundleBytes = 2 << 30

func StateDir() (string, error) {
	if os.Getenv("DEVSY_HOME") != "" {
		home, err := config.DefaultPathManager().DataDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "goals"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".devsy", "goals"), nil
}

func originKey(address string) string {
	if filepath.IsAbs(address) {
		return filepath.Clean(address)
	}
	u, err := url.Parse(address)
	if err == nil && u.Scheme == "file" {
		return filepath.Clean(filepath.FromSlash(u.Path))
	}
	return address
}

func openRepository(ctx context.Context, stateDir, origin string) (string, error) {
	sum := sha256.Sum256([]byte(origin))
	parent := filepath.Join(stateDir, ".repos")
	repo := filepath.Join(parent, hex.EncodeToString(sum[:])+".git")
	if _, err := os.Stat(repo); err == nil {
		return repo, nil
	}
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, "init-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, err := isolatedGit(
		ctx,
		tmp,
		nil,
		"init",
		"--bare",
		"--quiet",
		"--template=",
	); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, repo); err != nil {
		if _, statErr := os.Stat(repo); statErr != nil {
			return "", err
		}
	}
	return repo, nil
}

type bundleWriter struct {
	out  io.Writer
	left int64
}

func (w *bundleWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.left {
		return 0, errors.New("the result is larger than 2 GiB and was not brought over")
	}
	n, err := w.out.Write(p)
	w.left -= int64(n)
	return n, err
}

func ReceiveBundle(ctx context.Context, repo string, send func(io.Writer) error) (string, error) {
	file, err := os.CreateTemp("", "devsy-result-*.bundle")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	sendErr := send(&bundleWriter{out: file, left: maxBundleBytes})
	if err := errors.Join(sendErr, file.Close()); err != nil {
		return "", err
	}
	return git(ctx, repo, "bundle", "unbundle", file.Name())
}

func MergeCommand(repo, branch, base string) string {
	return "devsy branch merge --source " + quote(repo) + " --into " + quote("merge/"+branch) +
		" --from " + quote(base) + " -- " + quote(branch)
}

func copyBranch(ctx context.Context, record *Record, remoteKey string, progress io.Writer) {
	raw, err := git(ctx, "", "config", "--get", "remote.origin.url")
	if err != nil || repositoryKey(raw) != remoteKey {
		return
	}
	ref := headsPrefix + record.Branch
	if tip, _ := git(ctx, "", "rev-parse", "--verify", "--quiet", ref); tip != "" {
		if tip != record.Commit {
			_, _ = fmt.Fprintf(
				progress,
				"Branch %s already exists in the current clone and was left as it is.\n",
				record.Branch,
			)
		}
		return
	}
	if err := importBranch(ctx, record, ref); err != nil {
		_, _ = fmt.Fprintf(
			progress,
			"Branch %s was left as it is in the current clone: %v\n",
			record.Branch,
			err,
		)
	}
}

func importBranch(ctx context.Context, record *Record, ref string) error {
	env := []string{"GIT_ALLOW_PROTOCOL=file"}
	if _, err := isolatedGit(ctx, "", env, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head",
		"--no-recurse-submodules", "--", record.Repository, record.Commit); err != nil {
		return err
	}
	_, err := isolatedGit(ctx, "", nil, gitUpdateRef, "--no-deref", ref, record.Commit, "")
	return err
}

func (l *loop) saveBranch(ctx context.Context, branch, commit string) error {
	ref := headsPrefix + branch
	owner := "refs/devsy/goals/" + l.task.ID + "/result"
	saved, _ := git(ctx, l.task.Source, "rev-parse", "--verify", "--quiet", owner)
	tip, _ := git(ctx, l.task.Source, "rev-parse", "--verify", "--quiet", ref)
	if tip != "" && tip != saved && !l.ownsPriorResult(branch, tip) {
		return fmt.Errorf(
			"branch %s already exists and was left as it is; choose another task name",
			branch,
		)
	}
	zero := strings.Repeat("0", len(commit))
	cmd := gitCommand(ctx, l.task.Source, nil, gitUpdateRef, "--no-deref", "--stdin")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("update %s %s %s\nupdate %s %s %s\n",
		ref, commit, defaultOID(tip, zero), owner, commit, defaultOID(saved, zero)))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("update result branch: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (l *loop) ownsPriorResult(branch, tip string) bool {
	r := l.previous
	return r != nil && r.Repository == l.task.Source && r.Branch == branch &&
		batch.IsObject(r.Commit) && r.Commit == tip
}

func defaultOID(oid, zero string) string {
	if oid == "" {
		return zero
	}
	return oid
}

func repositoryKey(raw string) string {
	if filepath.IsAbs(raw) {
		return originKey(raw)
	}
	address, err := parseAddress(raw)
	if err != nil {
		return ""
	}
	return originKey(address.Repository)
}

func (p prepared) branchStillExists(ctx context.Context, record *Record) bool {
	if record.Branch == "" {
		return true
	}
	tip, err := git(ctx, p.task.Source, "rev-parse", "--verify", headsPrefix+record.Branch)
	return err == nil && tip == record.Commit
}

func (p prepared) describeBranch(ctx context.Context, record *Record) {
	if record.Branch == "" {
		return
	}
	record.Repository = p.task.Source
	record.MergeCommand = MergeCommand(record.Repository, record.Branch, record.BaseCommit)
	if p.origin != "" && p.task.Deliver == DeliverBranch && record.Outcome == OutcomeDelivered {
		copyBranch(ctx, record, p.origin, p.opts.Progress)
	}
}
