package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/gofrs/flock"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: teamplan run|status|answer|keep|land|mcp|standin")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "answer":
		err = cmdAnswer(os.Args[2:])
	case "land":
		err = cmdLand(os.Args[2:])
	case "mcp":
		err = cmdMCP(os.Args[2:])
	case "keep":
		err = cmdKeep(os.Args[2:])
	case "standin":
		err = cmdStandin(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %s", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "teamplan:", err)
		os.Exit(1)
	}
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	planFile := fs.String("plan", "", "plan file")
	dir := fs.String("dir", "", "directory for the plan's state")
	devsy := fs.String("devsy", "", "devsy program; when set, every task and the whole-project checks run in their own workspace")
	runner := fs.String("runner", "", "command that takes one task from goal to checked result")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *planFile == "" || *dir == "" {
		return errors.New("run needs --plan and --dir")
	}
	absPlan, err := filepath.Abs(*planFile)
	if err != nil {
		return err
	}
	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if self, err := os.Executable(); err == nil {
		_ = os.Setenv("TEAMPLAN", self)
	}
	_ = os.Setenv("TEAMPLAN_PLAN_DIR", filepath.Dir(absPlan))
	engine := &Engine{Dir: absDir, PlanFile: absPlan, Out: os.Stdout, Devsy: *devsy}
	if *runner != "" {
		engine.Runner = &externalRunner{command: *runner, dir: absDir}
	}
	if crashAt := os.Getenv("TEAMPLAN_CRASH_AFTER_INTEGRATED"); crashAt != "" {
		engine.CrashAfter = func(s *State) bool {
			if fmt.Sprint(len(s.Sequence)) == crashAt {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
			return false
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	state, err := engine.Run(ctx)
	if state != nil {
		fmt.Println()
		printStatus(os.Stdout, state)
	}
	if err != nil {
		return err
	}
	if state.Outcome != "complete" {
		os.Exit(2)
	}
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory for the plan's state")
	asJSON := fs.Bool("json", false, "print the saved state as JSON")
	events := fs.Bool("events", false, "also print what happened, in order")
	if err := fs.Parse(args); err != nil {
		return err
	}
	state, err := loadState(*dir)
	if err != nil {
		return err
	}
	if state == nil {
		return errors.New("no plan has run in " + *dir)
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(state, "", "  ")
		fmt.Println(string(raw))
		return nil
	}
	printStatus(os.Stdout, state)
	if *events {
		fmt.Println()
		for _, e := range state.Events {
			label := e.Task
			if label == "" {
				label = "plan"
			}
			fmt.Printf("%s  %-10s %-16s %s\n", e.At.Format("15:04:05"), label, e.Kind, e.Detail)
		}
	}
	return nil
}

func printStatus(out io.Writer, state *State) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TASK\tSTATE\tATTEMPTS\tAGENT\tNOTE")
	for _, id := range state.Order {
		t := state.Tasks[id]
		note := t.Reason
		if t.Question != "" {
			note = "asks: " + t.Question
		}
		if t.Status == statusIntegrated {
			note = "in the result"
		}
		if t.Status == statusPending {
			for _, need := range t.Needs {
				if dep := state.Tasks[need]; dep != nil && dep.Status != statusIntegrated {
					note = "held: needs " + need + ", which is " + dep.Status
				}
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", id, t.Status, t.Attempt, t.Agent, note)
	}
	_ = w.Flush()
	order := make([]string, 0, len(state.Sequence))
	for _, step := range state.Sequence {
		order = append(order, step.Task)
	}
	fmt.Fprintf(out, "\nAdded in this order: %s\n", strings.Join(order, ", "))
	fmt.Fprintf(out, "Conflicts: %d. Passed alone but failed combined: %d. Rejected attempts: %d. Reassigned: %d.\n",
		state.count("conflict"), state.count("combined_failed"), state.count("rejected"), state.count("reassigned"))
	for _, gate := range state.FinalChecks {
		verdict := "passed"
		if !gate.Passed {
			verdict = "FAILED"
		}
		fmt.Fprintf(out, "Final check %s on %s: %s\n", gate.Name, short(state.Head), verdict)
	}
	if state.Outcome != "" {
		fmt.Fprintf(out, "Outcome: %s. Result is branch team/%s in %s\n", state.Outcome, state.Name, "team.git")
	}
}

func cmdKeep(args []string) error {
	fs := flag.NewFlagSet("keep", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory for the plan's state")
	branch := fs.String("branch", "", "branch to create in the source repository")
	if err := fs.Parse(args); err != nil {
		return err
	}
	state, err := loadState(*dir)
	if err != nil {
		return err
	}
	if state == nil {
		return errors.New("no plan has run in " + *dir)
	}
	if state.Outcome != "complete" {
		return fmt.Errorf("the plan's outcome is %q; only a complete result can be kept", state.Outcome)
	}
	name := *branch
	if name == "" {
		name = "team/" + state.Name
	}
	if _, err := git(state.Source, "rev-parse", "--verify", "-q", "refs/heads/"+name); err == nil {
		return fmt.Errorf("branch %s already exists in %s", name, state.Source)
	}
	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if _, err := git(state.Source, "fetch", "-q", filepath.Join(absDir, "team.git"), "refs/heads/team/"+state.Name+":refs/heads/"+name); err != nil {
		return err
	}
	fmt.Printf("Branch %s in %s now holds the combined result (%s). Nothing was checked out or merged.\n", name, state.Source, short(state.Head))
	return nil
}

func cmdAnswer(args []string) error {
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory for the plan's state")
	task := fs.String("task", "", "task that asked")
	text := fs.String("text", "", "the answer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	state, err := loadState(*dir)
	if err != nil {
		return err
	}
	if state == nil {
		return errors.New("no plan has run in " + *dir)
	}
	lock := flock.New(filepath.Join(*dir, "team.lock"))
	if locked, lockErr := lock.TryLock(); lockErr != nil || !locked {
		return errors.New("the plan is running; stop it before answering")
	}
	defer func() { _ = lock.Unlock() }()
	t := state.Tasks[*task]
	if t == nil || t.Question == "" {
		return fmt.Errorf("task %q is not waiting for an answer", *task)
	}
	t.Answer = *text
	t.Question = ""
	t.Reason = ""
	t.Status = statusPending
	state.event(*task, "answered", *text)
	if err := state.save(*dir); err != nil {
		return err
	}
	fmt.Println("Saved. Run the plan again to continue.")
	return nil
}
