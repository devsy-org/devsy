package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/atomicfile"
)

type releaseJournal struct {
	Repository string `json:"repository,omitempty"`
	Remote     bool   `json:"remote,omitempty"`
	Base       string `json:"base"`
	BaseCommit string `json:"baseCommit"`
	Commit     string `json:"commit"`
	Release    string `json:"release"`
}

func journalPath(stateDir, id string) string {
	return filepath.Join(stateDir, id+".releasing.json")
}

func (p prepared) interruptedRelease(ctx context.Context) error {
	journal, err := p.readJournal()
	if err != nil {
		return err
	}
	where := p.releaseLocation(ctx, journal)
	return ask(
		fmt.Sprintf(
			"an earlier run of this task was stopped while it was releasing %s (commit %s); %s, "+
				"and the live site was not checked", journal.Release, journal.Commit, where),
		"Check the live site and the base, then run again with --fresh to start over?",
	)
}

func (p prepared) readJournal() (releaseJournal, error) {
	var journal releaseJournal
	root, err := os.OpenRoot(p.stateDir)
	if err != nil {
		return journal, err
	}
	defer func() { _ = root.Close() }()
	path := journalPath(p.stateDir, p.task.ID)
	raw, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		return journal, err
	}
	if err := json.Unmarshal(raw, &journal); err != nil {
		return journal, fmt.Errorf("read %s: %w", path, err)
	}
	return journal, nil
}

func (p prepared) releaseLocation(ctx context.Context, journal releaseJournal) string {
	switch now, ok := p.journalTip(ctx, journal); {
	case !ok:
		return "the base could not be confirmed"
	case now != "" && now == journal.Commit:
		return "the base already points at the change"
	case now != "" && now == journal.BaseCommit:
		return "the base still points at the commit before the change"
	default:
		return "the base no longer points at either commit"
	}
}

func (p prepared) journalTip(ctx context.Context, journal releaseJournal) (string, bool) {
	if journal.Repository != "" && journal.Repository != p.task.Source {
		return "", false
	}
	ref := headsPrefix + journal.Base
	if journal.Remote {
		if p.remote == nil {
			return "", false
		}
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		now, err := p.remote.tip(ctx, ref)
		return now, err == nil
	}
	now, err := git(ctx, p.task.Source, "rev-parse", "--verify", ref)
	return now, err == nil
}

func (l *loop) deliver(ctx context.Context, attempt Attempt) error {
	if err := l.withinLimits(); err != nil {
		return err
	}
	branch := "goal/" + l.task.ID
	if err := l.saveBranch(ctx, branch, attempt.Commit); err != nil {
		return fmt.Errorf("bring the change back as %s: %w", branch, err)
	}
	l.record.Branch = branch
	l.record.Commit = attempt.Commit
	if attempt.Preview != "" {
		l.record.Deployment = &Deployment{Target: l.target.Name(), Release: attempt.Preview}
	}
	saved := finding{
		attempt.Number,
		"change saved as branch " + branch,
		CheckerHost,
		true,
		attempt.Commit[:shortCommit],
	}
	l.gate(saved)
	if l.task.Deliver != DeliverMerge {
		return nil
	}
	if l.releaseNeedsYes() {
		if err := l.withinLimits(); err != nil {
			return err
		}
		return l.waitForYes(attempt)
	}
	return l.release(ctx, attempt)
}

func (l *loop) moveBase(ctx context.Context, attempt Attempt) error {
	journal, err := json.Marshal(releaseJournal{
		Repository: l.task.Source,
		Remote:     l.remote != nil,
		Base:       l.task.Base,
		BaseCommit: l.record.BaseCommit,
		Commit:     attempt.Commit,
		Release:    attempt.Preview,
	})
	if err != nil {
		return err
	}
	if err := atomicfile.Write(journalPath(l.stateDir, l.task.ID), journal, 0o600); err != nil {
		return err
	}
	l.journalWritten = true
	if l.beforeRelease != nil {
		if err := l.beforeRelease(); err != nil {
			l.unrecovered = true
			return err
		}
	}
	const name = "base has not moved since the checks ran"
	if err := l.changeBase(ctx, attempt.Commit, l.record.BaseCommit); err != nil {
		l.gate(finding{attempt.Number, name, CheckerHost, false, err.Error()})
		if l.remote != nil {
			return l.afterFailedPush(ctx, attempt, err)
		}
		if stuck := l.afterFailedMove(ctx, attempt); stuck != nil {
			return stuck
		}
		return remoteMoved()
	}
	now := l.task.Base + " now at " + attempt.Commit[:shortCommit]
	l.gate(finding{attempt.Number, name, CheckerHost, true, now})
	return nil
}

func remoteMoved() error {
	return reject(
		"the base moved while the change was being checked, so the evidence no longer describes " +
			"what would be delivered; run again on the new base",
	)
}

func (l *loop) afterFailedPush(ctx context.Context, attempt Attempt, cause error) error {
	if errors.Is(cause, errRemoteMoved) {
		return remoteMoved()
	}
	ctx, cancel := recovery(ctx)
	defer cancel()
	tip, err := l.remote.tip(ctx, l.remote.ref)
	if err == nil && tip == attempt.Commit && l.restoreBase(ctx, attempt) == nil {
		return reject("the push failed and the base was put back: " + cause.Error())
	}
	l.unrecovered = true
	return ask(
		"the push outcome is uncertain; the remote may still finish processing it",
		"Check where "+l.task.Base+" points, then run again with --fresh?",
	)
}

func (l *loop) afterFailedMove(ctx context.Context, attempt Attempt) error {
	ctx, cancel := recovery(ctx)
	defer cancel()
	now, err := git(ctx, l.task.Source, "rev-parse", "--verify", headsPrefix+l.task.Base)
	if err == nil && now != attempt.Commit && !l.contains(ctx, now, attempt.Commit) {
		return nil
	}
	if err == nil && now == attempt.Commit && l.restoreBase(ctx, attempt) == nil {
		return nil
	}
	l.unrecovered = true
	return ask(
		"moving the base branch failed and it could not be confirmed that the base is where it was",
		"Check where "+l.task.Base+" points, then run again with --fresh?",
	)
}

func (l *loop) contains(ctx context.Context, tip, commit string) bool {
	res, err := runShell(ctx, command{
		dir: l.task.Source, timeout: checkTimeout,
		run: "git merge-base --is-ancestor " + quote(commit) + " " + quote(tip),
	})
	return err != nil || res.Exit != 1
}

func (l *loop) restoreBase(ctx context.Context, attempt Attempt) error {
	return l.changeBase(ctx, l.record.BaseCommit, attempt.Commit)
}

func (l *loop) changeBase(ctx context.Context, to, from string) error {
	if l.remote != nil {
		pushCtx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		return l.remote.move(pushCtx, to, from)
	}
	_, err := git(ctx, l.task.Source, gitUpdateRef, headsPrefix+l.task.Base, to, from)
	return err
}

func recovery(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), commandTimeout)
}

func (l *loop) failedPromotion(ctx context.Context, attempt Attempt, cause error) error {
	ctx, cancel := recovery(ctx)
	defer cancel()
	refErr := l.restoreBase(ctx, attempt)
	_, unsure := errors.AsType[*uncertainError](cause)
	if refErr == nil && !unsure {
		return reject(
			"the release could not be made live, and the base was put back: " + cause.Error(),
		)
	}
	l.unrecovered = true
	base := "the base was put back"
	if refErr != nil {
		base = "the base could not be put back: " + refErr.Error()
	}
	return ask(
		fmt.Sprintf(
			"making the release live failed (%v) and may have changed the live site; %s",
			cause,
			base,
		),
		"Check the live site and the base branch by hand, then run again with --fresh?",
	)
}

func (l *loop) release(ctx context.Context, attempt Attempt) error {
	if err := l.withinLimits(); err != nil {
		return err
	}
	defer func() { l.record.releaseSettled = l.journalWritten && !l.unrecovered }()
	if err := l.moveBase(ctx, attempt); err != nil {
		return err
	}
	if !l.deploys() {
		l.record.Deployment = nil
		return nil
	}
	address, err := l.target.Promote(ctx, attempt.Preview)
	if err != nil {
		return l.failedPromotion(ctx, attempt, err)
	}
	l.record.Deployment.URL = address
	l.record.Deployment.Promoted = true
	live := l.newTry(attempt.Number)
	live.address = address
	live.liveChecks(ctx, "live site")
	if len(live.failures) == 0 {
		return nil
	}
	return l.rollBack(ctx, attempt, live.failures)
}

func (l *loop) rollBack(ctx context.Context, attempt Attempt, failures []string) error {
	ctx, cancel := recovery(ctx)
	defer cancel()
	rollbackErr := l.target.Rollback(ctx)
	refErr := l.restoreBase(ctx, attempt)
	restored := rollbackErr == nil && refErr == nil
	l.record.Deployment.RolledBack = rollbackErr == nil
	l.record.Deployment.Promoted = rollbackErr != nil
	l.gate(finding{
		attempt.Number, "live site put back to the earlier release", CheckerHost, restored,
		fmt.Sprint(errors.Join(rollbackErr, refErr)),
	})
	if !restored {
		l.unrecovered = true
		return ask(
			"the live site failed its checks after release and could not be put back automatically",
			"The live site may be broken: check it and roll back by hand?",
		)
	}
	return reject("the change passed on its own running version but failed on the live site, " +
		"so it was rolled back:\n" + strings.Join(failures, "\n"))
}
