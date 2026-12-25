package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const (
	exitDelivered   = 0
	exitError       = 1
	exitRejected    = 2
	exitNeedsPerson = 3
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdout, os.Stderr))
}

func dispatch(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: goalloop run --file task.json | goalloop verify DIR | goalloop serve --target-dir DIR")
		return exitError
	}
	switch args[0] {
	case "run":
		return runCommand(args[1:], stdout, stderr)
	case "serve":
		return serveCommand(args[1:], stderr)
	case "verify":
		return verifyCommand(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, "unknown command %q\n", args[0])
	return exitError
}

func serveCommand(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	targetDir := flags.String("target-dir", "", "folder of the local deploy target")
	addr := flags.String("addr", "127.0.0.1:8080", "address to serve the live release on")
	if err := flags.Parse(args); err != nil || *targetDir == "" {
		return exitError
	}
	server := &http.Server{
		Addr:              *addr,
		Handler:           liveHandler(filepath.Join(*targetDir, "live")),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Fprintf(stderr, "serving the live release on http://%s\n", *addr)
	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	return 0
}

func loadTask(path string) (Task, error) {
	var task Task
	raw, err := os.ReadFile(path)
	if err != nil {
		return task, err
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		return task, fmt.Errorf("read %s: %w", path, err)
	}
	switch {
	case !idPattern.MatchString(task.ID):
		return task, errors.New("id must be lower-case letters, digits, dots, dashes or underscores")
	case task.Goal == "" || task.Source == "" || task.Base == "" || task.Agent == "":
		return task, errors.New("goal, source, base and agent are required")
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

func runCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	file := flags.String("file", "", "task file")
	stateDir := flags.String("state", filepath.Join(os.TempDir(), "devsy-goals"), "where evidence is kept")
	targetDir := flags.String("target-dir", "", "folder of the local deploy target (default: <state>/target)")
	asJSON := flags.Bool("json", false, "print the record as JSON")
	fresh := flags.Bool("fresh", false, "ignore a saved record for this task")
	if err := flags.Parse(args); err != nil || *file == "" {
		return exitError
	}
	task, err := loadTask(*file)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	record, err := execute(ctx, task, options{stateDir: *stateDir, targetDir: *targetDir, fresh: *fresh, progress: stderr})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if *asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(record)
	} else {
		fmt.Fprintf(stdout, "%s: %s\n%s\nEvidence: %s\n", record.ID, record.Outcome, record.Reason,
			filepath.Join(record.EvidenceDir, "report.html"))
	}
	switch record.Outcome {
	case OutcomeDelivered:
		return exitDelivered
	case OutcomeRejected:
		return exitRejected
	}
	return exitNeedsPerson
}

type options struct {
	stateDir  string
	targetDir string
	fresh     bool
	progress  io.Writer
	wrap      func(Target) Target

	beforeRelease func() error
}

func execute(ctx context.Context, task Task, opts options) (*Record, error) {
	progress, fresh, targetDir := opts.progress, opts.fresh, opts.targetDir
	stateDir, err := filepath.Abs(opts.stateDir)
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
		targetAt: targetDir, record: record, progress: progress, browser: browser, wrap: opts.wrap, beforeRelease: opts.beforeRelease,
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

func verifyCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: goalloop verify EVIDENCE_DIR")
		return exitError
	}
	problems, err := verifyRecord(args[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if len(problems) == 0 {
		fmt.Fprintln(stdout, "the record matches its evidence")
		return 0
	}
	for _, problem := range problems {
		fmt.Fprintln(stdout, problem)
	}
	return exitRejected
}

func verifyRecord(dir string) ([]string, error) {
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
