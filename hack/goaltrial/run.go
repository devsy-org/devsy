package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/goal"
)

func reportPath(id string) string {
	return filepath.Join(evidenceFolder, id, "report.html")
}

func runGoal(ctx context.Context, cfg settings, loaded trial, item trialGoal) (row, error) {
	p, ok := loaded.project(item.Project)
	if !ok {
		return row{}, fmt.Errorf("goal %s names an unknown project %s", item.ID, item.Project)
	}
	dir, err := prepare(ctx, cfg.out, p)
	if err != nil {
		return row{}, err
	}
	task := goal.Task{
		ID: item.ID, Goal: item.Goal, Source: dir, Base: baseBranch, PassEnv: cfg.passEnv,
		Workspace: cfg.workspace(p, cfg.claude),
	}
	task.AgentName, task.Agent = splitAgent(cfg.writer)
	task.PlannerName, task.Planner = splitAgent(cfg.planner)
	started := time.Now()
	record, err := goal.Run(ctx, task, goal.Options{
		StateDir: filepath.Join(cfg.out, evidenceFolder), Progress: io.Discard,
	})
	entry := row{Goal: item, Seconds: int(time.Since(started).Seconds())}
	if err != nil {
		entry.Outcome, entry.Reason = outcomeError, err.Error()
		return entry, nil //nolint:nilerr // one broken run is a result of the trial, not the end of it
	}
	entry.Outcome, entry.Reason, entry.Attempts = record.Outcome, record.Reason, record.Attempts
	entry.Saved = record.FinishedAt.Before(started)
	entry.Report = reportPath(item.ID)
	return entry, nil
}

func run(ctx context.Context, cfg settings, stdout io.Writer) error {
	if cfg.writer == "" {
		return errors.New("name the writing agent with --writer")
	}
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	marks, err := readMarks(filepath.Join(cfg.out, resultsFile))
	if err != nil {
		return err
	}
	for _, item := range loaded.Goals {
		if !strings.HasPrefix(item.ID, cfg.only) {
			continue
		}
		say(stdout, "%s (%s) ... ", item.ID, item.Project)
		entry, err := runGoal(ctx, cfg, loaded, item)
		if err != nil {
			return err
		}
		say(stdout, "%s\n", entry.Outcome)
		marks[item.ID] = entry.marked(marks[item.ID])
		if err := errors.Join(save(cfg.out, ordered(loaded, marks)), ctx.Err()); err != nil {
			return err
		}
	}
	return closing(cfg, stdout)
}

func (entry row) marked(old row) row {
	if entry.Saved {
		entry.Mark, entry.Note, entry.Seconds = old.Mark, old.Note, old.Seconds
	}
	return entry
}

func ordered(loaded trial, marks map[string]row) []row {
	var rows []row
	for _, item := range loaded.Goals {
		if entry, known := marks[item.ID]; known {
			entry.Goal = item
			rows = append(rows, entry)
		}
	}
	return rows
}

func closing(cfg settings, stdout io.Writer) error {
	if cfg.claude {
		if err := usage(cfg, stdout); err != nil {
			return err
		}
	}
	say(stdout, "\nNext: goaltrial decoys --out %s (no agent needed). Then open %s, "+
		"fill the mark column of %s and run: goaltrial score --out %s\n",
		cfg.out, filepath.Join(cfg.out, "index.html"), filepath.Join(cfg.out, resultsFile), cfg.out)
	return nil
}

func writeCSV(path string, lines [][]string) error {
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".part-")
	if err != nil {
		return err
	}
	if err := errors.Join(csv.NewWriter(file).WriteAll(lines), file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return err
	}
	return os.Rename(file.Name(), path)
}

func readCSV(path string) ([][]string, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return nil, fmt.Errorf(
			"%s cannot be read, fix or move it before running again: %w",
			path,
			err,
		)
	}
	if len(records) == 0 {
		return nil, nil
	}
	return records[1:], nil
}

func save(out string, rows []row) error {
	lines := [][]string{
		{"id", "project", "kind", "outcome", "attempts", "seconds", "mark", "note", "reason"},
	}
	for _, entry := range rows {
		lines = append(lines, []string{
			entry.Goal.ID, entry.Goal.Project, entry.Goal.Kind, entry.Outcome,
			strconv.Itoa(entry.Attempts), strconv.Itoa(entry.Seconds), entry.Mark, entry.Note,
			strings.ReplaceAll(entry.Reason, "\n", " | "),
		})
	}
	if err := writeCSV(filepath.Join(out, resultsFile), lines); err != nil {
		return err
	}
	page, err := os.Create(
		filepath.Join(out, "index.html"),
	)
	if err != nil {
		return err
	}
	defer func() { _ = page.Close() }()
	return indexTemplate.Execute(page, rows)
}

func readMarks(path string) (map[string]row, error) {
	marks := map[string]row{}
	records, err := readCSV(path)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if len(record) < columnsCount {
			continue
		}
		attempts, _ := strconv.Atoi(record[4])
		seconds, _ := strconv.Atoi(record[5])
		marks[record[0]] = row{
			Goal:    trialGoal{ID: record[0], Project: record[1], Kind: record[2]},
			Outcome: record[3], Attempts: attempts, Seconds: seconds,
			Mark: strings.ToLower(strings.TrimSpace(record[6])), Note: record[7],
			Reason: strings.ReplaceAll(record[8], " | ", "\n"),
			Report: reportPath(record[0]),
		}
	}
	return marks, nil
}

var indexTemplate = template.Must(template.New("index").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Goal trial</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;margin:0;background:#f6f5f2;color:#1d1d1b}
main{max-width:1100px;margin:0 auto;padding:32px 20px}
table{border-collapse:collapse;width:100%;background:#fff;border:1px solid #dcd9d2}
td,th{padding:8px 10px;border-bottom:1px solid #eceae4;text-align:left;vertical-align:top}
.delivered{color:#1f7a4d;font-weight:600}.rejected,.error{color:#b3261e;font-weight:600}
.needs_person{color:#9a6700;font-weight:600}
small{color:#5d5b55}
</style></head><body><main>
<h1>Goal trial</h1>
<p>For each delivered result, open the report, look at the pictures and the change, and write
<b>right</b> or <b>wrong</b> in the mark column of results.csv. For a result that was rejected or
stopped to ask, write <b>fair</b> if stopping was the right call and <b>unfair</b> if the goal was
reasonable and the work was fine. Then run the score command.</p>
<table><tr><th>Goal</th><th>Outcome</th><th>What to look for</th><th>Mark</th></tr>
{{range .}}<tr>
<td><b>{{.Goal.ID}}</b> <small>{{.Goal.Project}}, {{.Goal.Kind}}</small><br>{{.Goal.Goal}}</td>
<td><span class="{{.Outcome}}">{{.Outcome}}</span><br>
<small>{{.Attempts}} attempt(s), {{.Seconds}} s</small><br>
{{if .Report}}<a href="{{.Report}}">report</a>{{end}}<br><small>{{.Reason}}</small></td>
<td>{{.Goal.Look}}</td><td>{{.Mark}} <small>{{.Note}}</small></td></tr>
{{end}}</table></main></body></html>
`))
