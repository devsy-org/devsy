package land

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

const handInAgain = "Hand the result in again."

func Add(ctx context.Context, req Request) (Record, error) {
	records, err := AddMany(ctx, req, []Item{{Result: req.Result, Task: req.Task, Goal: req.Goal}})
	if err != nil || len(records) == 0 {
		return Record{}, err
	}
	return records[0], nil
}

func AddMany(ctx context.Context, req Request, items []Item) ([]Record, error) {
	if len(items) == 0 {
		return nil, errors.New("no result to add")
	}
	if len(items) > 1 {
		req.Task = ""
	}
	l, refused, err := acquire(ctx, req, namedTasks(items))
	if err != nil {
		return nil, err
	}
	if l == nil {
		records := make([]Record, len(items))
		for i, item := range items {
			records[i] = refused
			records[i].Task = item.Task
		}
		return records, nil
	}
	defer func() { _ = l.lock.Unlock() }()
	defer l.close(ctx)
	if req.Remove {
		if err := l.removeWorkspace(ctx); err != nil {
			return nil, err
		}
		l.log.Setup = ""
		_ = l.saveLog()
		return []Record{
			l.answer(Refused, "the kept workspace was removed; nothing was added", ""),
		}, nil
	}
	return l.many(ctx, items)
}

func (l *lander) use(item Item) {
	l.req.Result, l.req.Task, l.req.Goal = item.Result, item.Task, item.Goal
	l.record = Record{Onto: l.req.Onto, Task: item.Task}
}

func (l *lander) one(ctx context.Context, item Item) (Record, error) {
	l.use(item)
	record, err := l.land(ctx)
	if err == nil && l.moved {
		l.moved = false
		l.use(item)
		record, err = l.land(ctx)
	}
	if err == nil {
		l.keepTurn(record.Outcome)
	}
	return record, err
}

func (l *lander) many(ctx context.Context, items []Item) ([]Record, error) {
	if len(items) == 1 {
		record, err := l.one(ctx, items[0])
		if err != nil {
			return nil, err
		}
		return []Record{record}, nil
	}
	records, done, err := l.together(ctx, items)
	if err != nil || done {
		return records, err
	}
	half := len(items) / 2
	first, err := l.many(ctx, items[:half])
	if err != nil {
		return first, err
	}
	second, err := l.many(ctx, items[half:])
	return append(first, second...), err
}

func newLander(req Request) (*lander, error) {
	common, err := git(req.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	l := &lander{req: req, record: Record{Onto: req.Onto, Task: req.Task}}
	l.dir = filepath.Join(common, "devsy-land", strings.ReplaceAll(req.Onto, "/", "__"))
	l.scratch = filepath.Join(l.dir, "merge")
	l.copy = filepath.Join(l.dir, "checks")
	if err := os.MkdirAll(filepath.Join(l.dir, "logs"), 0o750); err != nil {
		return nil, err
	}
	l.lock = flock.New(filepath.Join(l.dir, "lock"))
	return l, nil
}

func namedTasks(items []Item) []string {
	var tasks []string
	for _, item := range items {
		if item.Task != "" {
			tasks = append(tasks, item.Task)
		}
	}
	return tasks
}

func acquire(ctx context.Context, req Request, tasks []string) (*lander, Record, error) {
	l, err := newLander(req)
	if err != nil {
		return nil, Record{}, err
	}
	l.queued = tasks
	deadline := time.Now().Add(max(req.Wait, time.Second))
	for {
		ahead, locked := l.tryLock(ctx, deadline)
		if !locked {
			reason := "another result is being added to " + req.Onto + " and did not finish in time"
			return nil, l.answer(Refused, reason, handInAgain), nil
		}
		if ahead == "" {
			return l, Record{}, nil
		}
		_ = l.lock.Unlock()
		if pause(ctx, deadline) {
			continue
		}
		if ctx.Err() != nil {
			return nil, Record{}, ctx.Err()
		}
		reason := ahead + " was sent back and has the next turn on " + req.Onto + ", and did not come back in time"
		return nil, l.answer(Refused, reason, handInAgain), nil
	}
}

func (l *lander) tryLock(ctx context.Context, deadline time.Time) (ahead string, locked bool) {
	waitCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	ok, err := l.lock.TryLockContext(waitCtx, 100*time.Millisecond)
	if err != nil || !ok {
		return "", false
	}
	l.log = landLog{}
	if raw, readErr := os.ReadFile(filepath.Join(l.dir, "state.json")); readErr == nil {
		_ = json.Unmarshal(raw, &l.log)
	}
	return l.turnAhead(), true
}

func pause(ctx context.Context, deadline time.Time) bool {
	if time.Now().After(deadline) {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(150 * time.Millisecond):
		return true
	}
}

func (l *lander) expireTurns() {
	changed := false
	for len(l.log.Turns) > 0 {
		head := &l.log.Turns[0]
		if head.Until.IsZero() {
			head.Until = time.Now().Add(l.req.Turn)
			changed = true
		}
		if time.Now().Before(head.Until) {
			break
		}
		l.log.Turns = l.log.Turns[1:]
		changed = true
	}
	if changed {
		_ = l.saveLog()
	}
}

func (l *lander) turnAhead() string {
	l.expireTurns()
	if len(l.log.Turns) == 0 || len(l.queued) == 0 || l.req.Turn <= 0 {
		return ""
	}
	if slices.Contains(l.queued, l.log.Turns[0].Task) {
		return ""
	}
	return l.log.Turns[0].Task
}

func (l *lander) keepTurn(outcome string) {
	task := l.req.Task
	if task == "" || l.req.Turn <= 0 {
		return
	}
	has := slices.ContainsFunc(l.log.Turns, func(turn landTurn) bool { return turn.Task == task })
	switch outcome {
	case Conflict, FailsCombined:
		if !has {
			l.log.Turns = append(l.log.Turns, landTurn{Task: task})
		} else if l.log.Turns[0].Task == task {
			l.log.Turns[0].Until = time.Now().Add(l.req.Turn)
		}
	default:
		l.log.Turns = slices.DeleteFunc(
			l.log.Turns,
			func(turn landTurn) bool { return turn.Task == task },
		)
	}
	_ = l.saveLog()
}

func (l *lander) answer(outcome, reason, advice string) Record {
	l.record.Outcome = outcome
	l.record.Reason = reason
	l.record.Advice = advice
	return l.record
}

func (l *lander) close(ctx context.Context) {
	if l.req.Fresh {
		l.dropWorkspace(context.WithoutCancel(ctx))
	}
	refs, _ := git(l.req.Repo, "for-each-ref", "--format=%(refname)", "refs/devsy/land/")
	for name := range strings.FieldsSeq(refs) {
		_, _ = git(l.req.Repo, "update-ref", "-d", name)
	}
}

func (l *lander) saveLog() error {
	raw, err := json.MarshalIndent(l.log, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(l.dir, "state.json")
	if err := os.WriteFile(file+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}
