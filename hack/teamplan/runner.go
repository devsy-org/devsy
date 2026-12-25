package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type TaskFile struct {
	ID          string   `json:"id"`
	Goal        string   `json:"goal"`
	Source      string   `json:"source"`
	Base        string   `json:"base"`
	Checks      []Check  `json:"checks,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Pages       []string `json:"pages,omitempty"`
	Feedback    string   `json:"feedback,omitempty"`
	Answer      string   `json:"answer,omitempty"`
	Deliver     string   `json:"deliver"`
	MaxAttempts int      `json:"maxAttempts"`
	Agent       string   `json:"agent"`
}

type Evidence struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256,omitempty"`
}

type Gate struct {
	Name     string     `json:"name"`
	Checker  string     `json:"checker"`
	Passed   bool       `json:"passed"`
	Evidence []Evidence `json:"evidence,omitempty"`
	Detail   string     `json:"detail,omitempty"`
}

type Record struct {
	ID          string `json:"id"`
	Outcome     string `json:"outcome"`
	Reason      string `json:"reason,omitempty"`
	Question    string `json:"question,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Commit      string `json:"commit,omitempty"`
	BaseCommit  string `json:"baseCommit,omitempty"`
	Attempts    int    `json:"attempts,omitempty"`
	EvidenceDir string `json:"evidenceDir,omitempty"`
	Gates       []Gate `json:"gates,omitempty"`
}

const (
	outcomeDelivered   = "delivered"
	outcomeRejected    = "rejected"
	outcomeNeedsPerson = "needs_person"
)

type Runner interface {
	Run(ctx context.Context, task TaskFile, agentName string) Record
}

type externalRunner struct {
	command string
	dir     string
}

func (r *externalRunner) Run(ctx context.Context, task TaskFile, agentName string) Record {
	task.Agent = fmt.Sprintf("export DEVSY_TASK_ID=%s DEVSY_AGENT=%s\n%s", shQuote(task.ID), shQuote(agentName), task.Agent)
	evidence := filepath.Join(r.dir, "tasks", task.ID+"-"+short(task.Base))
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		return rejected(task, err.Error())
	}
	file := filepath.Join(evidence, "task.json")
	raw, _ := json.MarshalIndent(task, "", "  ")
	if err := os.WriteFile(file, raw, 0o644); err != nil {
		return rejected(task, err.Error())
	}
	out, code, err := runShell(ctx, evidence, r.command+" --file "+shQuote(file)+" --state "+shQuote(filepath.Join(r.dir, "goals"))+" --json", nil, filepath.Join(evidence, "runner.log"))
	if err != nil {
		return rejected(task, "runner did not finish: "+err.Error())
	}
	var record Record
	start := strings.LastIndex(out, "\n{")
	if start < 0 {
		start = strings.Index(out, "{")
	}
	if start < 0 || json.Unmarshal([]byte(out[start:]), &record) != nil {
		return rejected(task, fmt.Sprintf("runner exit %d without a record: %s", code, tail(out, 5)))
	}
	return record
}

type standinRunner struct {
	dir   string
	devsy string
	name  string
}

func (r *standinRunner) Run(ctx context.Context, task TaskFile, agentName string) Record {
	evidence := filepath.Join(r.dir, "tasks", task.ID+"-"+short(task.Base))
	work := filepath.Join(r.dir, "work", task.ID)
	_ = os.RemoveAll(work)
	_ = os.RemoveAll(evidence)
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		return rejected(task, err.Error())
	}
	rawTask, _ := json.MarshalIndent(task, "", "  ")
	_ = os.WriteFile(filepath.Join(evidence, "task.json"), rawTask, 0o644)
	record := Record{ID: task.ID, BaseCommit: task.Base, Attempts: 1, EvidenceDir: evidence, Branch: "goal/" + task.ID}
	finish := func(outcome, reason string) Record {
		record.Outcome = outcome
		record.Reason = reason
		raw, _ := json.MarshalIndent(record, "", "  ")
		_ = os.WriteFile(filepath.Join(evidence, "record.json"), raw, 0o644)
		return record
	}
	if _, err := git(r.dir, "clone", "-q", task.Source, work); err != nil {
		return finish(outcomeRejected, err.Error())
	}
	if _, err := git(work, "checkout", "-q", "--detach", task.Base); err != nil {
		return finish(outcomeRejected, err.Error())
	}
	run := func(command string, env []string, logFile string, pidFile ...string) (string, int, error) {
		return runShell(ctx, work, command, env, logFile, pidFile...)
	}
	var carried []string
	if r.devsy != "" {
		ws := &devsyWorkspace{
			binary: r.devsy, home: filepath.Join(r.dir, "devsy-home"), dir: work,
			id: strings.ToLower("team-" + r.name + "-" + task.ID), log: filepath.Join(evidence, "workspace.log"),
		}
		tools, err := carryTools(work, os.Getenv("TEAMPLAN_PLAN_DIR"))
		if err != nil {
			return finish(outcomeRejected, err.Error())
		}
		ws.remove()
		defer ws.remove()
		if err := ws.up(ctx); err != nil {
			return finish(outcomeRejected, err.Error())
		}
		record.Gates = append(record.Gates, Gate{Name: "workspace", Checker: "host", Passed: true, Detail: ws.id, Evidence: []Evidence{{Path: ws.log}}})
		run = func(command string, env []string, logFile string, _ ...string) (string, int, error) {
			return ws.run(ctx, command, env, logFile)
		}
		carried = tools
	}
	env := []string{
		"DEVSY_TASK=" + task.Goal,
		"DEVSY_TASK_ID=" + task.ID,
		"DEVSY_FEEDBACK=" + task.Feedback,
		"DEVSY_AGENT=" + agentName,
		"DEVSY_ANSWER=" + task.Answer,
	}
	agentLog := filepath.Join(evidence, "agent.log")
	pids := filepath.Join(r.dir, "pids")
	_ = os.MkdirAll(pids, 0o755)
	if len(carried) > 0 {
		task.Agent = "export " + strings.Join(carried, " ") + "\n" + task.Agent
	}
	out, code, err := run(task.Agent, env, agentLog, filepath.Join(pids, task.ID+".pid"))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return finish(outcomeRejected, "agent "+agentName+" was stuck and stopped at the time limit")
		}
		return finish(outcomeRejected, "agent "+agentName+" stopped: "+err.Error())
	}
	if code == 3 {
		record.Question = tail(out, 1)
		return finish(outcomeNeedsPerson, "agent asked a question")
	}
	if code != 0 {
		return finish(outcomeRejected, fmt.Sprintf("agent %s exited %d: %s", agentName, code, tail(out, 3)))
	}
	if _, err := git(work, "add", "-A"); err != nil {
		return finish(outcomeRejected, err.Error())
	}
	changed, _ := git(work, "diff", "--cached", "--name-only")
	if changed == "" {
		return finish(outcomeRejected, "agent "+agentName+" changed nothing")
	}
	var outside []string
	for _, file := range strings.Split(changed, "\n") {
		if !pathAllowed(task.Paths, file) {
			outside = append(outside, file)
		}
	}
	scope := Gate{Name: "scope", Checker: "host", Passed: len(outside) == 0, Detail: strings.Join(outside, ", ")}
	record.Gates = append(record.Gates, scope)
	if !scope.Passed {
		return finish(outcomeRejected, "changed files outside the task's paths: "+scope.Detail)
	}
	if _, err := git(work, "commit", "-q", "-m", task.ID+": "+firstLine(task.Goal)); err != nil {
		return finish(outcomeRejected, err.Error())
	}
	for _, check := range task.Checks {
		checkLog := filepath.Join(evidence, "check-"+check.Name+".log")
		checkOut, checkCode, checkErr := run(check.Run, nil, checkLog)
		gate := Gate{Name: check.Name, Checker: "host", Passed: checkErr == nil && checkCode == 0, Evidence: []Evidence{{Path: checkLog}}}
		if !gate.Passed {
			gate.Detail = tail(checkOut, 12)
		}
		record.Gates = append(record.Gates, gate)
		if !gate.Passed {
			return finish(outcomeRejected, "check "+check.Name+" failed on the task alone:\n"+gate.Detail)
		}
	}
	commit, err := git(work, "rev-parse", "HEAD")
	if err != nil {
		return finish(outcomeRejected, err.Error())
	}
	if _, err := git(work, "push", "-q", "-f", "origin", commit+":refs/heads/"+record.Branch); err != nil {
		return finish(outcomeRejected, err.Error())
	}
	record.Commit = commit
	_ = os.RemoveAll(work)
	return finish(outcomeDelivered, "")
}

func rejected(task TaskFile, reason string) Record {
	return Record{ID: task.ID, Outcome: outcomeRejected, Reason: reason, BaseCommit: task.Base}
}

func short(commit string) string {
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if len(line) > 60 {
		line = line[:60]
	}
	return line
}

func oneLine(text string) string {
	line := strings.Join(strings.Fields(text), " ")
	if len(line) > 140 {
		line = line[:140] + "..."
	}
	return line
}
