package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/goal"
)

func plannedChecks(out, id string) (goal.Plan, bool, error) {
	var plan goal.Plan
	path := filepath.Join(out, evidenceFolder, id, "baseline", "plan.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return plan, false, nil
	}
	if err != nil {
		return plan, false, err
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		return plan, false, fmt.Errorf("plan of %s: %w", id, err)
	}
	return plan, true, nil
}

func runDecoy(ctx context.Context, cfg settings, loaded trial, item trialGoal) ([]string, error) {
	plan, found, err := plannedChecks(cfg.out, item.ID)
	if err != nil || !found {
		return nil, err
	}
	p, ok := loaded.project(item.Project)
	if !ok {
		return nil, fmt.Errorf("goal %s names an unknown project %s", item.ID, item.Project)
	}
	dir, err := prepare(ctx, cfg.out, p)
	if err != nil {
		return nil, err
	}
	task := goal.Task{
		ID: item.ID + "-decoy", Goal: item.Goal, Source: dir, Base: baseBranch, MaxAttempts: 1,
		Agent: item.Decoy, AgentName: "decoy", Plan: &plan,
		Workspace: cfg.workspace(p, false),
	}
	record, err := goal.Run(
		ctx,
		task,
		goal.Options{StateDir: filepath.Join(cfg.out, evidenceFolder), Fresh: true},
	)
	if err != nil {
		return nil, err
	}
	result := decoyCaught
	switch {
	case record.Outcome == goal.OutcomeDelivered:
		result = decoyThrough
	case record.Attempts == 0:
		result = decoyUnjudged
	}
	reason := strings.ReplaceAll(record.Reason, "\n", " | ")
	return []string{item.ID, result, record.Outcome, item.DecoyFlaw, reason}, nil
}

func decoyLine(
	ctx context.Context,
	cfg settings,
	loaded trial,
	item trialGoal,
) (line []string, note string, err error) {
	if !strings.HasPrefix(item.ID, cfg.only) {
		earlier, err := readDecoys(cfg.out)
		return earlier[item.ID], "", err
	}
	line, err = runDecoy(ctx, cfg, loaded, item)
	if err != nil {
		return nil, "", err
	}
	if line == nil {
		return nil, item.ID + " ... skipped, the planner wrote no plan for it\n", nil
	}
	return line, fmt.Sprintf("%s ... %s (%s)\n", item.ID, line[1], line[2]), nil
}

func decoys(ctx context.Context, cfg settings, stdout io.Writer) error {
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	lines := [][]string{{"id", "result", "outcome", "flaw", "reason"}}
	for _, item := range loaded.Goals {
		if item.Decoy == "" {
			continue
		}
		line, note, err := decoyLine(ctx, cfg, loaded, item)
		if err != nil {
			return err
		}
		say(stdout, "%s", note)
		if line != nil {
			lines = append(lines, line)
		}
	}
	if err := writeCSV(filepath.Join(cfg.out, decoysFile), lines); err != nil {
		return err
	}
	say(
		stdout,
		"\nEach decoy is a wrong change judged by the planner's own checks. One that got through "+
			"means those checks were too weak. Details: %s\n",
		filepath.Join(cfg.out, decoysFile),
	)
	return nil
}

func readDecoys(out string) (map[string][]string, error) {
	found := map[string][]string{}
	records, err := readCSV(filepath.Join(out, decoysFile))
	for _, record := range records {
		if len(record) > 0 {
			found[record[0]] = record
		}
	}
	return found, err
}

type decoyTally struct {
	judged   int
	through  int
	unjudged int
}

func decoyCounts(out string) (decoyTally, error) {
	records, err := readCSV(filepath.Join(out, decoysFile))
	var t decoyTally
	for _, record := range records {
		if len(record) < 2 {
			continue
		}
		switch record[1] {
		case decoyThrough:
			t.through++
			t.judged++
		case decoyUnjudged:
			t.unjudged++
		default:
			t.judged++
		}
	}
	return t, err
}
