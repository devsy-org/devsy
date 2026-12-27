package goal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

const (
	AnswerRelease   = "release"
	awaitingRelease = "release"
)

var costPattern = regexp.MustCompile(
	`"(?:total_)?cost_usd"\s*:\s*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)`,
)

type Spent struct {
	Seconds     int     `json:"seconds"`
	AgentRuns   int     `json:"agentRuns"`
	USD         float64 `json:"usd"`
	Unreported  int     `json:"agentRunsWithoutCost,omitempty"`
	LimitUSD    float64 `json:"limitUsd,omitempty"`
	LimitMinute int     `json:"limitMinutes,omitempty"`
}

func lower(first, second float64) float64 {
	if first <= 0 || (second > 0 && second < first) {
		return second
	}
	return first
}

func (l *loop) setLimits() {
	if l.record.Spent == nil {
		l.record.Spent = &Spent{}
	}
	l.record.Spent.LimitUSD = lower(l.task.MaxCostUSD, l.contract.MaxCostUSD)
	l.record.Spent.LimitMinute = int(
		lower(float64(l.task.MaxMinutes), float64(l.contract.MaxMinutes)),
	)
}

func (l *loop) elapsed() time.Duration {
	if !l.resumedAt.IsZero() {
		return l.previousTime + time.Since(l.resumedAt)
	}
	return time.Since(l.record.StartedAt)
}

func (l *loop) timeLeft() time.Duration {
	limit := time.Duration(l.record.Spent.LimitMinute) * time.Minute
	if limit <= 0 {
		return agentTimeout
	}
	return min(agentTimeout, limit-l.elapsed())
}

func (l *loop) agentTime() time.Duration { return max(l.timeLeft(), time.Second) }

func (l *loop) countAgentRun(logPath, command string) error {
	spent := l.record.Spent
	spent.AgentRuns++
	raw, _ := os.ReadFile(logPath) //nolint:gosec // the log of the agent this run started
	if command != "" {
		raw = bytes.Replace(raw, []byte(command), nil, 1)
	}
	matches := costPattern.FindAllSubmatch(raw, -1)
	if len(matches) == 0 {
		spent.Unreported++
	}
	for _, match := range matches {
		if value, err := strconv.ParseFloat(string(match[1]), 64); err == nil {
			spent.USD += value
		}
	}
	return l.withinLimits()
}

func (l *loop) withinLimits() error {
	spent := l.record.Spent
	spent.Seconds = int(l.elapsed().Seconds())
	if spent.LimitUSD > 0 && spent.USD >= spent.LimitUSD {
		return ask(
			fmt.Sprintf("the agents have spent $%.2f, and the limit for this run is $%.2f",
				spent.USD, spent.LimitUSD),
			"Run again with a higher --max-cost, or stop here?",
		)
	}
	if spent.LimitMinute > 0 && l.timeLeft() <= 0 {
		return ask(
			fmt.Sprintf("the run has taken %d minutes, and its limit is %d",
				spent.Seconds/secondsPerMinute, spent.LimitMinute),
			"Run again with a higher --max-minutes, or stop here?",
		)
	}
	return nil
}

func (l *loop) releaseNeedsYes() bool {
	if l.remote != nil {
		return true
	}
	if l.task.Deliver != DeliverMerge || l.task.ReleaseUnasked {
		return false
	}
	return l.contract.Deploy != nil || l.contract.ConfirmRelease
}

func (l *loop) waitForYes(attempt Attempt) error {
	l.record.Awaiting = awaitingRelease
	l.gate(finding{
		attempt.Number, "a person agrees before the change goes live", CheckerHost, true,
		"stopped before the base branch moves and the release is made live",
	})
	return ask(
		"every check passed and the change is saved as "+l.record.Branch+
			"; moving "+l.task.Base+" and making the release live cannot be taken back by Devsy alone",
		"Make it live? Run again with --answer "+AnswerRelease+", or keep the branch and stop here.",
	)
}

func pendingRelease(p *prepared) *Record {
	record, err := readRecord(p.dir)
	waiting := err == nil && record.Awaiting == awaitingRelease &&
		record.Request == requestOf(p.task)
	if !waiting || p.opts.Fresh {
		return nil
	}
	return record
}

func (l *loop) readopt() error {
	if l.task.Plan != nil {
		l.adopt(*l.task.Plan)
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(l.dir, baselineFolder, "plan.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var plan Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return err
	}
	if err := l.requireHostTrust(liveCommands(plan.Checks)); err != nil {
		return err
	}
	l.adopt(plan)
	return nil
}

func (l *loop) stillAsChecked(ctx context.Context, baseCommit string) error {
	branch, _ := git(ctx, l.task.Source, "rev-parse", "--verify", headsPrefix+l.record.Branch)
	if baseCommit != l.record.BaseCommit && l.remote != nil {
		l.record.Awaiting = ""
		return remoteMoved()
	}
	if branch == l.record.Commit && baseCommit == l.record.BaseCommit {
		return nil
	}
	return ask(
		"the base branch or "+l.record.Branch+" changed since the checks ran, so the evidence no "+
			"longer describes what would go live",
		"Run again with --fresh on the new base?",
	)
}

func (l *loop) previewAgain(ctx context.Context, attempt *Attempt) error {
	dir := filepath.Join(l.work, "release")
	if err := l.checkout(ctx, attempt.Commit, dir); err != nil {
		return err
	}
	logPath := filepath.Join(l.dir, attemptFolder(attempt.Number), "release-build.log")
	ok, detail, err := l.build(ctx, dir, logPath)
	if err != nil {
		return err
	}
	if !l.gate(
		finding{attempt.Number, "the approved commit builds again", CheckerHost, ok, detail},
		logPath,
	) {
		return reject("the approved commit no longer builds: " + detail)
	}
	attempt.Preview = l.record.Deployment.Release
	if _, err := l.target.Preview(
		ctx,
		attempt.Preview,
		l.output(dir),
	); err != nil {
		return reject("the approved release could not be put up again: " + err.Error())
	}
	l.record.AttemptLog = append(l.record.AttemptLog, *attempt)
	return nil
}

func (l *loop) resumeRelease(ctx context.Context, baseCommit string) error {
	if err := l.stillAsChecked(ctx, baseCommit); err != nil {
		return err
	}
	if err := l.readContract(ctx); err != nil {
		return err
	}
	if err := l.readopt(); err != nil {
		return err
	}
	if err := l.withinLimits(); err != nil {
		return err
	}
	return l.releaseApproved(ctx)
}

func (l *loop) releaseApproved(ctx context.Context) error {
	if err := l.openTarget(); err != nil {
		return err
	}
	defer l.cleanup(context.WithoutCancel(ctx))
	attempt := Attempt{Number: l.record.Attempts, Commit: l.record.Commit}
	if l.deploys() {
		if err := l.previewAgain(ctx, &attempt); err != nil {
			return err
		}
	}
	if err := l.withinLimits(); err != nil {
		return err
	}
	l.record.Awaiting, l.record.Question = "", ""
	l.gate(finding{
		attempt.Number,
		"a person said yes to the release",
		"person",
		true,
		"--answer " + AnswerRelease,
	})
	return l.release(ctx, attempt)
}

func (p prepared) resume(ctx context.Context, record *Record) (*Record, error) {
	browser, err := findBrowser()
	if err != nil {
		return nil, err
	}
	if record.Deployment == nil && record.Commit == "" {
		return nil, errors.New("the saved record names nothing to release; run again with --fresh")
	}
	run := &loop{
		task: p.task, stateDir: p.stateDir, dir: p.dir, work: filepath.Join(p.dir, "work"),
		targetAt: p.opts.TargetDir, record: record, progress: p.opts.Progress, browser: browser,
		wrap: p.opts.Wrap, beforeRelease: p.opts.beforeRelease, workspaces: map[string]string{},
		resumedAt: p.startedAt, remote: p.remote, origin: p.origin, trustSource: p.trustSource,
		trustErr: p.trustErr,
	}
	if record.Spent != nil {
		run.previousTime = time.Duration(record.Spent.Seconds) * time.Second
	}
	released := run.resumeRelease(ctx, p.baseCommit)
	if record.Spent != nil {
		record.Spent.Seconds = int(run.elapsed().Seconds())
	}
	if err := settle(record, released); err != nil {
		return nil, err
	}
	withdraw(ctx, p.task, record)
	return record, nil
}
