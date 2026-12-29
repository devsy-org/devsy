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
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
)

const long = `Run an agent task to the finish: give a goal, get a checked branch (experimental).

Where "devsy agent start" leaves an agent working and you judge the result,
"devsy agent run" waits and judges it for you. Devsy has an agent write the
change in its own workspace, then checks the result in a clean copy. Use
--test-check for checks in the project folder. If the project builds a site,
Devsy also checks the running version and compares pictures before and after.
Nothing the writing agent says counts as proof. The project
describes how it is built and checked in .devsy/delivery.json, the same file
"devsy branch merge" uses. It is read from the base commit and may not be
changed by the agent.

The result is a branch goal/<name>, a record of every check with who made it, and
a report page. The same evidence is attached to the repository under
refs/devsy/goals/<name>/evidence.

In Devsy 1.36.0 and later, --source also accepts a Git address or an existing
workspace. Devsy fetches the Git base on each run. A workspace supplies its
checked-out commit without uncommitted changes and supports branch delivery
only. For both, Devsy keeps the result in its own repository and prints a
branch merge command. Use --context and --provider to find an existing source
workspace, and --workspace-context and --workspace-provider for the workspaces
Devsy starts. Those workspaces refuse host access. Merge delivery for a Git
address requires --answer release on the command line.

Exit code 0 means delivered. 2 means rejected: no attempt passed every check,
and nothing was delivered. 3 means Devsy stopped to ask you something; run
again with --answer.`

const example = `- A goal, a real agent, and a second agent that writes the checks:

    $ devsy agent run --goal "Show a yearly price on the pricing page" \
        --agent claude --planner codex --pass-env ANTHROPIC_API_KEY --pass-env CODEX_API_KEY

- An agent that uses your key without reading it, and reaches one other host:

    $ devsy agent run --goal "Show a yearly price on the pricing page" --agent claude \
        --key anthropic --allow-host registry.npmjs.org \
        --check 'yearly=curl -fsS "$DEVSY_URL/pricing.html" | grep -q "a year"' --page /pricing.html

- Your own checks instead of a planner:

    $ devsy agent run --goal "Show a yearly price on the pricing page" --agent claude \
        --check 'yearly=curl -fsS "$DEVSY_URL/pricing.html" | grep -q "a year"' --page /pricing.html

- Check that a record still matches its evidence:

    $ devsy agent verify ~/.devsy/goals/show-a-yearly-price`

const (
	exitRejected    = 2
	exitNeedsPerson = 3
	defaultAttempts = 2
	slugLength      = 40
)

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

type runCmd struct {
	file              string
	goal              string
	id                string
	source            string
	base              string
	agent             string
	planner           string
	reviewer          string
	checks            []string
	testChecks        []string
	pages             []string
	paths             []string
	passEnv           []string
	keys              []string
	allowHosts        []string
	answer            string
	deliver           string
	attempts          int
	state             string
	fallbackImage     string
	onThisMachine     bool
	fresh             bool
	maxMinutes        int
	maxCost           float64
	releaseUnasked    bool
	workspaceContext  string
	workspaceProvider string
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
	cmd.goalFlags(c)
	cmd.runFlags(c)
	return c
}

func (cmd *runCmd) goalFlags(c *cobra.Command) {
	f := c.Flags()
	f.StringVar(&cmd.file, "file", "", "Task file (JSON) instead of the flags below")
	f.StringVar(&cmd.goal, "goal", "", "What should be true when the work is done")
	f.StringVar(&cmd.id, "name", "", "Name for this task (default: from the goal)")
	f.StringVar(&cmd.source, "source", ".", "Local Git folder, Git address or existing workspace")
	f.StringVar(&cmd.base, "base", "",
		"Branch to start from (default: the local or address branch, then the remote default)")
	f.StringVar(
		&cmd.agent,
		"agent",
		"",
		"Agent that writes the change, as a built-in name or name=command",
	)
	f.StringVar(&cmd.planner, "planner", "", "A different agent that turns the goal into checks")
	f.StringVar(&cmd.reviewer, "reviewer", "",
		"A different agent, as name=command, that approves or rejects the change")
	f.StringArrayVar(&cmd.checks, "check", nil,
		"Live goal check as name=command; it must fail before the change and pass after")
	f.StringArrayVar(
		&cmd.testChecks,
		"test-check",
		nil,
		"Goal check in the project folder as name=command; it must fail before the change and pass after",
	)
	f.StringArrayVar(
		&cmd.pages,
		"page",
		nil,
		"Address path of a page that should look different afterwards",
	)
	f.StringArrayVar(&cmd.paths, "path", nil, "Path the change must stay inside")
}

func (cmd *runCmd) runFlags(c *cobra.Command) {
	f := c.Flags()
	f.StringArrayVar(&cmd.passEnv, "pass-env", nil,
		"Host environment variable the agents receive; its value is not saved")
	f.StringArrayVar(&cmd.keys, "key", nil,
		"API key the writer and planner may use but not read, as in devsy workspace limit "+
			"(experimental); build and test workspaces are not limited")
	f.StringArrayVar(&cmd.allowHosts, "allow-host", nil,
		"Host the writer and planner may reach. With this or --key, only their workspaces are "+
			"limited; build and test workspaces hold no key but have normal network access")
	f.StringVar(&cmd.answer, "answer", "", "Answer to the question an earlier run stopped on")
	f.StringVar(&cmd.deliver, "deliver", goal.DeliverBranch,
		"branch leaves goal/<name>; merge also moves the base and makes the change live")
	f.IntVar(&cmd.attempts, "attempts", defaultAttempts, "How many times the agent may try")
	f.StringVar(
		&cmd.state,
		"state",
		"",
		"Where evidence and repositories are kept (default: ~/.devsy/goals)",
	)
	f.StringVar(&cmd.fallbackImage, "fallback-image", "",
		"Image for the workspaces when the project has no dev container")
	f.BoolVar(&cmd.onThisMachine, "on-this-machine", false,
		"Run the agent and project commands here (local Git sources only)")
	f.StringVar(&cmd.workspaceContext, "workspace-context", "",
		"Context for generated writer and check workspaces")
	f.StringVar(&cmd.workspaceProvider, "workspace-provider", "",
		"Provider for generated writer and check workspaces")
	f.BoolVar(&cmd.fresh, "fresh", false, "Ignore a saved result for this task")
	f.IntVar(&cmd.maxMinutes, "max-minutes", 0, "Stop and ask when the run has taken this long")
	f.Float64Var(&cmd.maxCost, "max-cost", 0,
		"Stop and ask when the agents report having spent this many US dollars")
	f.BoolVar(&cmd.releaseUnasked, "release-without-asking", false,
		"With --deliver merge on a local source, go live without waiting for --answer release")
}

func splitAgent(value string) (name, command string) {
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

func (cmd *runCmd) parseChecks() ([]goal.Check, error) {
	var checks []goal.Check
	for _, group := range []struct {
		flag    string
		stage   string
		entries []string
	}{
		{"--check", "", cmd.checks},
		{"--test-check", goal.StageTest, cmd.testChecks},
	} {
		for _, entry := range group.entries {
			name, command, found := strings.Cut(entry, "=")
			if !found || name == "" || command == "" {
				return nil, fmt.Errorf("%s %q must be name=command", group.flag, entry)
			}
			checks = append(checks, goal.Check{Name: name, Run: command, Stage: group.stage})
		}
	}
	return checks, nil
}

func (cmd *runCmd) fromFile() (goal.Task, error) {
	if len(cmd.testChecks) > 0 {
		return goal.Task{}, errors.New(
			"--test-check cannot be used with --file; set stage test in the task file",
		)
	}
	task, err := goal.LoadTask(cmd.file)
	if err == nil && cmd.answer != "" {
		task.Answer = cmd.answer
	}
	return task, err
}

func (cmd *runCmd) task() (goal.Task, error) {
	if cmd.file != "" {
		if len(cmd.keys)+len(cmd.allowHosts) > 0 {
			return goal.Task{}, errors.New("--key and --allow-host cannot be used with --file; " +
				"set workspace.keys and workspace.allowHosts in the task file")
		}
		return cmd.fromFile()
	}
	task := goal.Task{
		ID:             cmd.id,
		Goal:           cmd.goal,
		Source:         cmd.source,
		Base:           cmd.base,
		Pages:          cmd.pages,
		Paths:          cmd.paths,
		PassEnv:        cmd.passEnv,
		Answer:         cmd.answer,
		Deliver:        cmd.deliver,
		MaxAttempts:    cmd.attempts,
		MaxMinutes:     cmd.maxMinutes,
		MaxCostUSD:     cmd.maxCost,
		ReleaseUnasked: cmd.releaseUnasked,
	}
	if task.ID == "" {
		task.ID = slug(cmd.goal)
	}
	task.AgentName, task.Agent = splitAgent(cmd.agent)
	task.PlannerName, task.Planner = splitAgent(cmd.planner)
	task.ReviewerName, task.Reviewer = splitAgent(cmd.reviewer)
	var err error
	if task.Checks, err = cmd.parseChecks(); err != nil {
		return task, err
	}
	if !cmd.onThisMachine {
		task.Workspace = &goal.WorkspaceSpec{
			FallbackImage: cmd.fallbackImage, Keys: cmd.keys, AllowHosts: cmd.allowHosts,
		}
	} else if len(cmd.keys)+len(cmd.allowHosts) > 0 {
		return task, errors.New("--key and --allow-host cannot be used with --on-this-machine")
	}
	return task, nil
}

func (cmd *runCmd) stateDir() (string, error) {
	if cmd.state != "" {
		return cmd.state, nil
	}
	return goal.StateDir()
}

func (cmd *runCmd) configureWorkspaces(task *goal.Task, globalFlags *flags.GlobalFlags) error {
	if task.Workspace != nil {
		if cmd.workspaceProvider != "" {
			task.Workspace.Provider = cmd.workspaceProvider
		}
		if cmd.workspaceContext != "" {
			task.Workspace.Context = cmd.workspaceContext
		}
	}
	if globalFlags.DevsyHome == "" {
		return nil
	}
	return os.Setenv("DEVSY_HOME", globalFlags.DevsyHome)
}

func sourceWorkspace(task goal.Task, global *flags.GlobalFlags) (goal.WorkspaceAccess, error) {
	spec := goal.WorkspaceSpec{Context: global.Context, Provider: global.Provider}
	if task.Workspace != nil {
		spec.Devsy = task.Workspace.Devsy
	}
	if spec.Devsy == "" {
		var err error
		spec.Devsy, err = os.Executable()
		if err != nil {
			return goal.WorkspaceAccess{}, err
		}
	}
	client := batch.CLIWorkspaces{Binary: spec.Devsy}
	if spec.Context != "" {
		client.Global = append(client.Global, names.FlagValue(names.Context, spec.Context))
	}
	if spec.Provider != "" {
		client.Global = append(client.Global, names.FlagValue(names.Provider, spec.Provider))
	}
	return goal.WorkspaceAccess{Context: spec.Context, Exec: client.Exec}, nil
}

func (cmd *runCmd) run(
	ctx context.Context,
	globalFlags *flags.GlobalFlags,
	stdout, stderr io.Writer,
) error {
	task, err := cmd.task()
	if err != nil {
		return err
	}
	if err := cmd.configureWorkspaces(&task, globalFlags); err != nil {
		return err
	}
	state, err := cmd.stateDir()
	if err != nil {
		return err
	}
	access, err := sourceWorkspace(task, globalFlags)
	if err != nil {
		return err
	}
	return runTask(ctx, task, goal.Options{
		StateDir: state, Fresh: cmd.fresh, Progress: stderr, SourceWorkspace: access,
		ReleaseApproved: cmd.answer == goal.AnswerRelease,
	}, resultOutput{out: stdout, format: globalFlags.ResultFormat})
}

type resultOutput struct {
	out    io.Writer
	format string
}

func runTask(ctx context.Context, task goal.Task, opts goal.Options, result resultOutput) error {
	mode, err := output.ResolveMode(result.format)
	if err != nil {
		return err
	}
	record, err := goal.Run(ctx, task, opts)
	if err != nil {
		return err
	}
	if err := show(result.out, record, mode); err != nil {
		return err
	}
	return exitFor(record.Outcome)
}

func show(stdout io.Writer, record *goal.Record, mode string) error {
	if mode != output.ModeJSON {
		printRecord(stdout, record)
		return nil
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(record)
}

func exitFor(outcome string) error {
	switch outcome {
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
	if record.Repository != "" {
		_, _ = fmt.Fprintf(
			out,
			"Repository: %s\nMerge:      %s\n",
			record.Repository,
			record.MergeCommand,
		)
	}
	_, _ = fmt.Fprintf(out, "Report:   %s\n", filepath.Join(record.EvidenceDir, "report.html"))
	_, _ = fmt.Fprintf(out, "Evidence: %s in the repository\n", record.EvidenceRef)
}

type verifyCmd struct {
	requireDelivered bool
}

func NewVerifyCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var cmd verifyCmd
	c := &cobra.Command{
		Use:   "verify <evidence folder>",
		Short: "Check that the record of an agent run still matches its evidence",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(
				args[0],
				resultOutput{out: c.OutOrStdout(), format: globalFlags.ResultFormat},
			)
		},
	}
	c.Flags().BoolVar(&cmd.requireDelivered, "require-delivered", false,
		"Exit 3 if the evidence matches but the goal was not delivered")
	return c
}

func (cmd verifyCmd) run(dir string, result resultOutput) error {
	mode, err := output.ResolveMode(result.format)
	if err != nil {
		return err
	}
	verdict, err := goal.Verify(dir)
	if err != nil {
		return err
	}
	if err := cmd.showVerification(result.out, verdict, mode); err != nil {
		return err
	}
	if !verdict.Matches {
		return &clierr.CommandExitError{Code: exitcode.GoalEvidenceMismatch}
	}
	if cmd.requireDelivered && verdict.Outcome != goal.OutcomeDelivered {
		return &clierr.CommandExitError{Code: exitcode.GoalNotDelivered}
	}
	return nil
}

func (cmd verifyCmd) showVerification(out io.Writer, verdict goal.Verification, mode string) error {
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(verdict)
	}
	if verdict.Matches {
		if cmd.requireDelivered && verdict.Outcome != goal.OutcomeDelivered {
			_, err := fmt.Fprintf(
				out,
				"The evidence matches, but the goal was not delivered (%s).\n",
				batch.Printable(verdict.Outcome),
			)
			return err
		}
		_, err := fmt.Fprintln(out, "The record matches its evidence.")
		return err
	}
	for _, problem := range verdict.Problems {
		if _, err := fmt.Fprintln(out, problem); err != nil {
			return err
		}
	}
	return nil
}
