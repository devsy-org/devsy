package land

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

type group struct {
	tip     string
	checks  []Check
	commits []string
	merged  []int
	alone   []int
}

func (l *lander) gather(items []Item) (group, bool) {
	ref := "refs/heads/" + l.req.Onto
	tip, err := git(l.req.Repo, "rev-parse", "--verify", "-q", ref)
	if err != nil || l.checkedOut(ref) {
		return group{}, false
	}
	checks, err := l.checks(tip)
	if err != nil || len(checks) == 0 {
		return group{}, false
	}
	g := group{tip: tip, checks: checks}
	for _, item := range items {
		commit, err := git(l.req.Repo, "rev-parse", "--verify", item.Result+"^{commit}")
		if err != nil {
			return group{}, false
		}
		g.commits = append(g.commits, commit)
	}
	return g, true
}

func (l *lander) mergeGroup(g *group, items []Item) {
	for i, item := range items {
		l.use(item)
		if l.fitsBatch(g.tip, g.commits[i]) && len(l.merge(g.commits[i])) == 0 {
			g.merged = append(g.merged, i)
			continue
		}
		g.alone = append(g.alone, i)
	}
}

func completed(records []Record) []Record {
	return slices.DeleteFunc(records, func(record Record) bool { return record.Outcome == "" })
}

func (l *lander) together(ctx context.Context, items []Item) ([]Record, bool, error) {
	g, ok := l.gather(items)
	if !ok {
		return nil, false, nil
	}
	if err := l.prepare(g.tip, g.commits...); err != nil {
		return nil, false, err
	}
	l.mergeGroup(&g, items)
	if len(g.merged) < 2 {
		return nil, false, nil
	}
	if err := l.export("HEAD"); err != nil {
		return nil, false, err
	}
	l.record = Record{}
	_, _, passed := l.runChecks(ctx, g.checks, fmt.Sprintf("together-%d", len(g.merged)))
	if err := errors.Join(ctx.Err(), l.broken); err != nil {
		return nil, false, err
	}
	if !passed {
		return nil, false, nil
	}
	return l.publishGroup(ctx, g, items)
}

func (l *lander) publishGroup(ctx context.Context, g group, items []Item) ([]Record, bool, error) {
	if l.checkedOut("refs/heads/" + l.req.Onto) {
		return nil, false, nil
	}
	evidence := l.record.Evidence
	candidate, moved, err := l.advance(g.tip)
	if err != nil || !moved {
		return nil, false, err
	}
	records := make([]Record, len(items))
	for _, i := range g.merged {
		l.use(items[i])
		l.keepTurn(Added)
		base, _ := git(l.req.Repo, "merge-base", g.tip, g.commits[i])
		records[i] = Record{
			Base:     base,
			Since:    l.since(base, g.tip),
			Outcome:  Added,
			Onto:     l.req.Onto,
			Tip:      candidate,
			Previous: g.tip,
			Result:   g.commits[i],
			Task:     items[i].Task,
			Advice:   "Start further work from " + l.req.Onto + ".",
			Evidence: evidence,
		}
	}
	for _, i := range g.alone {
		if records[i], err = l.one(ctx, items[i]); err != nil {
			return completed(records), true, err
		}
	}
	return records, true, nil
}
