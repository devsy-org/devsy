package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type releaseJournal struct {
	Base       string `json:"base"`
	BaseCommit string `json:"baseCommit"`
	Commit     string `json:"commit"`
	Release    string `json:"release"`
}

func journalPath(stateDir, id string) string {
	return filepath.Join(stateDir, id+".releasing.json")
}

func interruptedRelease(ctx context.Context, stateDir string, task Task) error {
	raw, err := os.ReadFile(journalPath(stateDir, task.ID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var journal releaseJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		return fmt.Errorf("read %s: %w", journalPath(stateDir, task.ID), err)
	}
	now, _ := git(ctx, task.Source, "rev-parse", "--verify", headsPrefix+journal.Base)
	where := "the base is somewhere else (" + now + ")"
	switch now {
	case journal.Commit:
		where = "the base already points at the change"
	case journal.BaseCommit:
		where = "the base still points at the commit before the change"
	}
	return ask(
		fmt.Sprintf(
			"an earlier run of this task was stopped while it was releasing %s (commit %s); %s, "+
				"and the live site was not checked", journal.Release, journal.Commit, where),
		"Check the live site and the base, then run again with --fresh to start over?",
	)
}

func (l *loop) deliver(ctx context.Context, attempt Attempt) error {
	branch := "goal/" + l.task.ID
	if _, err := git(
		ctx,
		l.task.Source,
		gitUpdateRef,
		headsPrefix+branch,
		attempt.Commit,
	); err != nil {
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
		return l.waitForYes(attempt)
	}
	return l.release(ctx, attempt)
}

func (l *loop) moveBase(ctx context.Context, attempt Attempt) error {
	journal, err := json.Marshal(releaseJournal{
		Base:       l.task.Base,
		BaseCommit: l.record.BaseCommit,
		Commit:     attempt.Commit,
		Release:    attempt.Preview,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(journalPath(l.stateDir, l.task.ID), journal, 0o600); err != nil {
		return err
	}
	if l.beforeRelease != nil {
		if err := l.beforeRelease(); err != nil {
			return err
		}
	}
	const name = "base has not moved since the checks ran"
	ref := headsPrefix + l.task.Base
	if _, err := git(
		ctx,
		l.task.Source,
		gitUpdateRef,
		ref,
		attempt.Commit,
		l.record.BaseCommit,
	); err != nil {
		l.gate(finding{attempt.Number, name, CheckerHost, false, err.Error()})
		if stuck := l.afterFailedMove(ctx, attempt); stuck != nil {
			return stuck
		}
		return reject(
			"the base moved while the change was being checked, so the evidence no longer describes " +
				"what would be delivered; run again on the new base",
		)
	}
	now := l.task.Base + " now at " + attempt.Commit[:shortCommit]
	l.gate(finding{attempt.Number, name, CheckerHost, true, now})
	return nil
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
	_, err := git(
		ctx,
		l.task.Source,
		gitUpdateRef,
		headsPrefix+l.task.Base,
		l.record.BaseCommit,
		attempt.Commit,
	)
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
	defer func() {
		if !l.unrecovered {
			_ = os.Remove(journalPath(l.stateDir, l.task.ID))
		}
	}()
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
