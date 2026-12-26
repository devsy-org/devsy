package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
)

const long = `Run an agent task to the finish: give a goal, get a checked branch (experimental).

Where "devsy agent start" leaves an agent working and you judge the result,
"devsy agent run" waits and judges it for you. Devsy has an agent write the
change in its own workspace, then checks the result
itself: in a clean copy, as a running version, and in pictures of every page
before and after. Nothing the writing agent says counts as proof. The project
describes how it is built and checked in .devsy/delivery.json, the same file
"devsy branch merge" uses. It is read from the base commit and may not be
changed by the agent.

The result is a branch goal/<id>, a record of every check with who made it, and
a report page. The same evidence is attached to the repository under
refs/devsy/goals/<id>/evidence.

Exit code 0 means delivered. 2 means rejected: no attempt passed every check,
and nothing was delivered. 3 means Devsy stopped to ask you something; run
again with --answer.`

const example = `- A goal, a real agent, and a second agent that writes the checks:

    $ devsy agent run --goal "Show a yearly price on the pricing page" \
        --agent claude --planner codex --pass-env ANTHROPIC_API_KEY --pass-env CODEX_API_KEY

- Your own checks instead of a planner:

    $ devsy agent run --goal "Show a yearly price on the pricing page" --agent claude \
        --check 'yearly=curl -fsS "$DEVSY_URL/pricing.html" | grep -q "a year"' --page /pricing.html

- Check that a record still matches its evidence:

    $ devsy agent verify ~/.devsy/goals/show-a-yearly-price`

const (
	exitRejected    = 2
	exitNeedsPerson = 3
	slugLength      = 40
)

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

type runCmd struct {
	file          string
	goal          string
	id            string
	source        string
	base          string
	agent         string
	planner       string
	reviewer      string
	checks        []string
	pages         []string
	paths         []string
	passEnv       []string
	answer        string
	deliver       string
	attempts      int
	state         string
	fallbackImage string
	onThisMachine bool
	fresh         bool
}

func NewRunCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &runCmd{}
	c := &cobra.Command{
		Use:     "run",
		Short:   "Have an agent reach a goal, wait, and check the result independently",
		Long:    long,
		Example: example,
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			ctx, cancel := up.WithSignals(c.Context())
			defer cancel()
			return cmd.run(ctx, globalFlags, c.OutOrStdout(), c.ErrOrStderr())
		},
	}
	f := c.Flags()
	f.StringVar(&cmd.file, "file", "", "Task file (JSON) instead of the flags below")
	f.StringVar(&cmd.goal, "goal", "", "What should be true when the work is done")
	f.StringVar(&cmd.id, "id", "", "Name for this task (default: from the goal)")
	f.StringVar(&cmd.source, "source", ".", "Git repository to change")
	f.StringVar(&cmd.base, "base", "", "Branch to start from (default: the current branch)")
	f.StringVar(
		&cmd.agent,
		"agent",
		"",
		"Agent that writes the change, as a built-in name or name=command",
	)
	f.StringVar(&cmd.planner, "planner", "", "A different agent that turns the goal into checks")
	f.StringVar(
		&cmd.reviewer,
		"reviewer",
		"",
		"A different agent, as name=command, that approves or rejects the change",
	)
	f.StringArrayVar(
		&cmd.checks,
		"check",
		nil,
		"Goal check as name=command; it must fail before the change and pass after",
	)
	f.StringArrayVar(
		&cmd.pages,
		"page",
		nil,
		"Address path of a page that should look different afterwards",
	)
	f.StringArrayVar(&cmd.paths, "path", nil, "Path the change must stay inside")
	f.StringArrayVar(
		&cmd.passEnv,
		"pass-env",
		nil,
		"Host environment variable the agents receive; its value is not saved",
	)
	f.StringVar(&cmd.answer, "answer", "", "Answer to the question an earlier run stopped on")
	f.StringVar(
		&cmd.deliver,
		"deliver",
		goal.DeliverBranch,
		"branch leaves goal/<id>; merge also moves the base and makes the change live",
	)
	f.IntVar(&cmd.attempts, "attempts", 2, "How many times the agent may try")
	f.StringVar(&cmd.state, "state", "", "Where evidence is kept (default: ~/.devsy/goals)")
	f.StringVar(
		&cmd.fallbackImage,
		"fallback-image",
		"",
		"Image for the workspaces when the project has no dev container",
	)
	f.BoolVar(
		&cmd.onThisMachine,
		"on-this-machine",
		false,
		"Run the agent command and the project's commands here, not in workspaces",
	)
	f.BoolVar(&cmd.fresh, "fresh", false, "Ignore a saved result for this task")
	return c
}

func splitAgent(value string) (string, string) {
	name, command, found := strings.Cut(value, "=")
	if !found || strings.ContainsAny(name, " \t/") {
		return value, ""
	}
	return name, command
}

func slug(text string) string {
	out := strings.Trim(slugPattern.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if len(out) > slugLength {
		out = strings.Trim(out[:slugLength], "-")
	}
	return out
}

func (cmd *runCmd) task(ctx context.Context) (goal.Task, error) {
	if cmd.file != "" {
		task, err := goal.LoadTask(cmd.file)
		if err != nil {
			return task, err
		}
		if cmd.answer != "" {
			task.Answer = cmd.answer
		}
		return task, nil
	}
	task := goal.Task{
		ID: cmd.id, Goal: cmd.goal, Base: cmd.base, Pages: cmd.pages, Paths: cmd.paths,
		PassEnv: cmd.passEnv, Answer: cmd.answer, Deliver: cmd.deliver, MaxAttempts: cmd.attempts,
	}
	source, err := filepath.Abs(cmd.source)
	if err != nil {
		return task, err
	}
	task.Source = source
	if task.ID == "" {
		task.ID = slug(cmd.goal)
	}
	if task.Base == "" {
		out, err := exec.CommandContext(ctx, "git", "-C", source, "symbolic-ref", "--short", "HEAD").
			Output()
		if err != nil {
			return task, errors.New("name the branch to start from with --base")
		}
		task.Base = strings.TrimSpace(string(out))
	}
	task.AgentName, task.Agent = splitAgent(cmd.agent)
	task.PlannerName, task.Planner = splitAgent(cmd.planner)
	task.ReviewerName, task.Reviewer = splitAgent(cmd.reviewer)
	for _, entry := range cmd.checks {
		name, command, found := strings.Cut(entry, "=")
		if !found || name == "" || command == "" {
			return task, fmt.Errorf("--check %q must be name=command", entry)
		}
		task.Checks = append(task.Checks, goal.Check{Name: name, Run: command})
	}
	if !cmd.onThisMachine {
		task.Workspace = &goal.WorkspaceSpec{FallbackImage: cmd.fallbackImage}
	}
	return task, nil
}

func (cmd *runCmd) run(
	ctx context.Context,
	globalFlags *flags.GlobalFlags,
	stdout, stderr io.Writer,
) error {
	task, err := cmd.task(ctx)
	if err != nil {
		return err
	}
	if task.Workspace != nil {
		task.Workspace.Provider = globalFlags.Provider
		if globalFlags.DevsyHome != "" {
			if err := os.Setenv("DEVSY_HOME", globalFlags.DevsyHome); err != nil {
				return err
			}
		}
	}
	state := cmd.state
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		state = filepath.Join(home, ".devsy", "goals")
	}
	record, err := goal.Run(
		ctx,
		task,
		goal.Options{StateDir: state, Fresh: cmd.fresh, Progress: stderr},
	)
	if err != nil {
		return err
	}
	mode, err := output.ResolveMode(globalFlags.ResultFormat)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(record); err != nil {
			return err
		}
	} else {
		printRecord(stdout, record)
	}
	switch record.Outcome {
	case goal.OutcomeDelivered:
		return nil
	case goal.OutcomeRejected:
		return &clierr.CommandExitError{Code: exitRejected}
	}
	return &clierr.CommandExitError{Code: exitNeedsPerson}
}

func printRecord(out io.Writer, record *goal.Record) {
	_, _ = fmt.Fprintf(out, "%s: %s\n%s\n", record.ID, record.Outcome, record.Reason)
	if record.Question != "" {
		_, _ = fmt.Fprintf(out, "Question: %s\n", record.Question)
	}
	if record.Branch != "" {
		_, _ = fmt.Fprintf(out, "Branch:   %s (%.10s)\n", record.Branch, record.Commit)
	}
	_, _ = fmt.Fprintf(out, "Report:   %s\n", filepath.Join(record.EvidenceDir, "report.html"))
	_, _ = fmt.Fprintf(out, "Evidence: %s in the repository\n", record.EvidenceRef)
}

func NewVerifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify <evidence folder>",
		Short: "Check that the record of an agent run still matches its evidence",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			problems, err := goal.Verify(args[0])
			if err != nil {
				return err
			}
			if len(problems) == 0 {
				_, _ = fmt.Fprintln(c.OutOrStdout(), "The record matches its evidence.")
				return nil
			}
			for _, problem := range problems {
				_, _ = fmt.Fprintln(c.OutOrStdout(), problem)
			}
			return &clierr.CommandExitError{Code: exitRejected}
		},
	}
}
