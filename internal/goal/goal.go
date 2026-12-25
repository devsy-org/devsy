package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func LoadTask(path string) (Task, error) {
	var task Task
	raw, err := os.ReadFile(path)
	if err != nil {
		return task, err
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		return task, fmt.Errorf("read %s: %w", path, err)
	}
	return task, nil
}

func Normalize(task Task) (Task, error) {
	switch {
	case !idPattern.MatchString(task.ID):
		return task, errors.New("id must be lower-case letters, digits, dots, dashes or underscores")
	case task.Goal == "" || task.Source == "" || task.Base == "" || (task.Agent == "" && task.AgentName == ""):
		return task, errors.New("goal, source, base and agent are required")
	case task.Agent == "" && (task.Workspace == nil || task.Workspace.AgentsOnHost):
		return task, errors.New("a built-in agent name needs a workspace; give a command to run on this machine")
	case task.Workspace != nil && task.Workspace.AgentsOnHost && task.PlannerName != "" && task.Planner == "":
		return task, errors.New("a built-in planner name needs a workspace; give a command to run on this machine")
	}
	if task.Deliver == "" {
		task.Deliver = DeliverBranch
	}
	if task.Deliver != DeliverBranch && task.Deliver != DeliverMerge {
		return task, errors.New("deliver must be branch or merge")
	}
	if task.MaxAttempts <= 0 {
		task.MaxAttempts = 2
	}
	return task, nil
}

func savedRecord(dir string, task Task, baseCommit string) *Record {
	raw, err := os.ReadFile(filepath.Join(dir, "record.json"))
	if err != nil {
		return nil
	}
	var record Record
	if json.Unmarshal(raw, &record) != nil {
		return nil
	}
	sameBase := record.BaseCommit == baseCommit
	alreadyMerged := record.Outcome == OutcomeDelivered && task.Deliver == DeliverMerge && record.Commit == baseCommit
	if (!sameBase && !alreadyMerged) || record.Goal != task.Goal || record.Outcome == OutcomeNeedsPerson {
		return nil
	}
	return &record
}

type Options struct {
	StateDir  string
	TargetDir string
	Fresh     bool
	Progress  io.Writer
	Wrap      func(Target) Target

	beforeRelease func() error
}

func Run(ctx context.Context, task Task, opts Options) (*Record, error) {
	task, err := Normalize(task)
	if err != nil {
		return nil, err
	}
	if opts.Progress == nil {
		opts.Progress = io.Discard
	}
	progress, fresh, targetDir := opts.Progress, opts.Fresh, opts.TargetDir
	stateDir, err := filepath.Abs(opts.StateDir)
	if err != nil {
		return nil, err
	}
	if targetDir == "" {
		targetDir = filepath.Join(stateDir, "target")
	}
	baseCommit, err := git(ctx, task.Source, "rev-parse", "--verify", task.Base+"^{commit}")
	if err != nil {
		return nil, err
	}
	if task.Deliver == DeliverMerge {
		bare, _ := git(ctx, task.Source, "rev-parse", "--is-bare-repository")
		head, _ := git(ctx, task.Source, "symbolic-ref", "--short", "HEAD")
		if bare != "true" && head == task.Base {
			return nil, errors.New("deliver merge would move the branch that is checked out in " + task.Source +
				"; use deliver branch there, or point source at a bare repository")
		}
	}
	dir := filepath.Join(stateDir, task.ID)
	if !fresh {
		if record := savedRecord(dir, task, baseCommit); record != nil {
			fmt.Fprintf(progress, "returning the saved record for %s on %s\n", task.ID, baseCommit[:10])
			return record, nil
		}
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(stateDir, task.ID+".lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("task %s is already running here (remove %s if it is not): %w", task.ID, lockPath, err)
	}
	_ = lock.Close()
	defer os.Remove(lockPath)
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	browser, err := findBrowser()
	if err != nil {
		return nil, err
	}
	record := &Record{
		ID: task.ID, Goal: task.Goal, BaseCommit: baseCommit, EvidenceDir: dir,
		StartedAt: time.Now().UTC(), Gates: []Gate{},
	}
	run := &loop{
		task: task, stateDir: stateDir, dir: dir, work: filepath.Join(dir, "work"),
		targetAt: targetDir, record: record, progress: progress, browser: browser, wrap: opts.Wrap, beforeRelease: opts.beforeRelease,
		workspaces: map[string]string{},
	}
	record.Writer = run.writerName()
	if fresh {
		_ = os.Remove(journalPath(stateDir, task.ID))
	}
	err = interruptedRelease(ctx, stateDir, task)
	if err == nil {
		err = run.run(ctx)
	}
	var stopped *stop
	switch {
	case err == nil:
		record.Outcome = OutcomeDelivered
		record.Reason = verdict(record)
	case errors.As(err, &stopped):
		record.Outcome = stopped.outcome
		record.Reason = stopped.reason
		record.Question = stopped.question
	default:
		return nil, err
	}
	if record.Outcome != OutcomeDelivered {
		record.Commit = ""
		if record.Branch != "" && task.Deliver == DeliverMerge {
			_, _ = git(ctx, task.Source, "update-ref", "-d", "refs/heads/"+record.Branch)
			record.Branch = ""
		}
	}
	if record.Outcome == OutcomeDelivered {
		if problem := independence(record); problem != "" {
			record.Outcome = OutcomeNeedsPerson
			record.Reason = problem
		}
	}
	record.FinishedAt = time.Now().UTC()
	record.EvidenceRef = "refs/devsy/goals/" + task.ID + "/evidence"
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "record.json"), append(raw, '\n'), 0o644); err != nil {
		return nil, err
	}
	if err := writeReport(record, dir); err != nil {
		return nil, err
	}
	if err := attachEvidence(context.WithoutCancel(ctx), task.Source, dir, record); err != nil {
		fmt.Fprintf(progress, "the evidence could not be attached to the repository: %v\n", err)
	}
	return record, nil
}

func verdict(record *Record) string {
	passed := 0
	for _, gate := range record.Gates {
		if gate.Attempt == record.Attempts && gate.Passed {
			passed++
		}
	}
	return fmt.Sprintf("attempt %d passed all %d checks, none of them made by the agent that wrote the change", record.Attempts, passed)
}

func independence(record *Record) string {
	for _, gate := range record.Gates {
		if gate.Attempt != record.Attempts {
			continue
		}
		if !gate.Passed {
			return "a check failed on the delivered attempt: " + gate.Name
		}
		if gate.Checker == record.Writer || gate.Checker == "reviewer "+record.Writer {
			return "the check " + gate.Name + " was made by the agent that wrote the change"
		}
	}
	return ""
}

func Verify(dir string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "record.json"))
	if err != nil {
		return nil, err
	}
	var record Record
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	var problems []string
	for _, gate := range record.Gates {
		for _, item := range gate.Evidence {
			sum, err := hashFile(filepath.Join(dir, item.Path))
			switch {
			case err != nil:
				problems = append(problems, fmt.Sprintf("%s: evidence %s is missing", gate.Name, item.Path))
			case sum != item.SHA256:
				problems = append(problems, fmt.Sprintf("%s: evidence %s was changed after the check", gate.Name, item.Path))
			}
		}
	}
	if record.Outcome == OutcomeDelivered {
		if problem := independence(&record); problem != "" {
			problems = append(problems, problem)
		}
		if record.Commit == "" {
			problems = append(problems, "a delivered record names no commit")
		}
	}
	return problems, nil
}

func attachEvidence(ctx context.Context, source, dir string, record *Record) error {
	gitDir, err := git(ctx, source, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	index, err := os.CreateTemp("", "goal-evidence-index-")
	if err != nil {
		return err
	}
	_ = index.Close()
	_ = os.Remove(index.Name())
	defer os.Remove(index.Name())
	env := []string{"GIT_INDEX_FILE=" + index.Name(), "GIT_DIR=" + gitDir, "GIT_WORK_TREE=" + dir}
	if _, err := gitEnv(ctx, dir, env, "add", "-A", "--force", "."); err != nil {
		return err
	}
	tree, err := gitEnv(ctx, dir, env, "write-tree")
	if err != nil {
		return err
	}
	message := fmt.Sprintf("evidence for goal %s: %s", record.ID, record.Outcome)
	args := []string{"-c", "user.name=Devsy goal", "-c", "user.email=goal@devsy.invalid", "commit-tree", tree, "-m", message}
	if record.Commit != "" {
		args = append(args, "-p", record.Commit)
	}
	commit, err := git(ctx, source, args...)
	if err != nil {
		return err
	}
	_, err = git(ctx, source, "update-ref", record.EvidenceRef, commit)
	return err
}
