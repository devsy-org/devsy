package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	comparecmd "github.com/devsy-org/devsy/cmd/compare"
	"github.com/devsy-org/devsy/cmd/flags"
	goalcmd "github.com/devsy-org/devsy/cmd/goal"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/codingagent"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

const long = `Run coding agents and review their work (experimental).

Use start for a task in a running workspace. The agent keeps working after you
close the terminal as long as the workspace and its host keep running. Use run
for a goal whose result Devsy waits for and checks independently.`

const example = `- Start a named task and check on it later:

    $ devsy agent start my-workspace --name fix-login --task "Fix the login redirect" \
        --agent claude --pass-env ANTHROPIC_API_KEY
    $ devsy agent status my-workspace fix-login
    $ devsy agent logs my-workspace fix-login --follow

- Wait for a goal with an independent check:

    $ devsy agent run --goal "Fix the login redirect" --agent claude \
        --test-check 'login=make test-login' --pass-env ANTHROPIC_API_KEY

- Inspect a named task. After reading the diff, set review_id to the printed
  Review ID. If no ID is available, do not keep or discard it from this review.

    $ devsy agent review my-workspace fix-login

  To keep it:

    $ devsy agent keep my-workspace fix-login --review-id "$review_id"

  Or to discard it:

    $ devsy agent discard my-workspace fix-login --review-id "$review_id"`

const (
	exitNotDone = 1
	slugLength  = 24
)

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

type exitError struct {
	code   int
	text   string
	reason clierr.Code
}

func (e *exitError) Error() string { return e.text }

func (e *exitError) ExitCode() int { return e.code }

func (e *exitError) Unwrap() error {
	return &clierr.CLIError{Code: e.reason, Message: e.text}
}

func NewAgentCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	agentCmd := &cobra.Command{
		Use:     "agent",
		Short:   "Leave a coding agent working in a workspace (experimental)",
		Long:    long,
		Example: example,
	}
	agentCmd.AddCommand(
		newStartCmd(globalFlags),
		newStatusCmd(globalFlags),
		newLogsCmd(globalFlags),
		newWaitCmd(globalFlags),
		newAnswerCmd(globalFlags),
		newResumeCmd(globalFlags),
		newStopCmd(globalFlags),
		newDiffCmd(globalFlags),
		newReviewCmd(globalFlags),
		newKeepCmd(globalFlags),
		newDiscardCmd(globalFlags),
		comparecmd.NewCompareCmd(globalFlags),
		goalcmd.NewRunCmd(globalFlags),
		goalcmd.NewVerifyCmd(globalFlags),
		goalcmd.NewBundleCmd(globalFlags),
	)
	return agentCmd
}

type startCmd struct {
	setup       cliflags.SetupGate
	provided    []string
	task        string
	taskFile    string
	agent       string
	name        string
	passEnv     []string
	waitingExit int
	loginExit   int
	timeout     time.Duration
	replace     bool
	follow      bool
}

func newStartCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &startCmd{}
	c := &cobra.Command{
		PreRunE: cmd.setup.Validate,
		Use:     "start <workspace>",
		Short:   "Start an agent on a task in a running workspace and return",
		Args:    cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(c.Context(), globalFlags, args[0])
		},
	}
	cliflags.Add(
		c,
		cliflags.String(&cmd.task, names.Task, "", "What the agent should do"),
		cliflags.String(&cmd.taskFile, names.TaskFile, "", "File holding the task"),
		cliflags.String(&cmd.agent, names.Agent, "",
			"Agent to run, as a built-in name or name=command"),
		cliflags.String(&cmd.name, names.Name, "", "Name for this task (default: from the task)"),
		cliflags.StringArray(&cmd.passEnv, names.PassEnv, nil,
			"Host environment variable the agent receives; its value is not saved"),
		cliflags.Int(&cmd.waitingExit, names.WaitingExit, 0,
			"Exit status with which a name=command agent says it needs input"),
		cliflags.Int(&cmd.loginExit, names.LoginExit, 0,
			"Exit status with which a name=command agent says it is not signed in"),
		cliflags.Duration(
			&cmd.timeout,
			names.Timeout,
			0,
			"Time limit for the agent (default: none)",
		),
		cliflags.Bool(&cmd.follow, names.Follow, false, "Stay and show the agent's output"),
	)
	cmd.setup.Register(c)
	c.Flags().BoolVar(&cmd.replace, "replace", false,
		"Start over a finished task of the same name; its output is removed")
	return c
}

func (cmd *startCmd) run(ctx context.Context, globalFlags *flags.GlobalFlags, ws string) error {
	c, err := newClient(globalFlags)
	if err != nil {
		return err
	}
	if cmd.provided, err = c.heldKeys(ws, cmd.passEnv); err != nil {
		return err
	}
	request, err := cmd.request()
	if err != nil {
		return err
	}
	c.setup = cmd.setup
	state, err := c.request(ctx, ws, "start", request)
	c.setup = cliflags.SetupGate{}
	if err != nil {
		return err
	}
	warnIdleShutdown(ctx, globalFlags, ws)
	if cmd.follow {
		return c.watch(ctx, ws, state.Name, os.Stdout)
	}
	return c.started(ws, state)
}

func (cmd *startCmd) request() (agenttask.Request, error) {
	request := agenttask.Request{
		Name: cmd.name, Replace: cmd.replace,
	}
	if cmd.timeout < 0 {
		return request, fmt.Errorf("%s cannot be negative", names.Flag(names.Timeout))
	}
	request.TimeoutSeconds = int(math.Ceil(cmd.timeout.Seconds()))
	task, err := readTask(cmd.task, cmd.taskFile)
	if err != nil {
		return request, err
	}
	agent, err := cmd.parseAgent()
	if err != nil {
		return request, err
	}
	env, err := batch.PassedEnv(cmd.passEnv)
	if err != nil {
		return request, err
	}
	if request.Name == "" {
		request.Name = slug(task)
	}
	request.Task, request.Env = task, env
	request.Agent, request.Command = agent.Name, agent.Command
	request.ResumeCommand, request.SessionFormat = agent.Resume, agent.Session
	request.WaitingExit, request.LoginExit = agent.WaitingExit, agent.LoginExit
	request.LoginText = agent.LoginText
	return request, agenttask.ValidName(request.Name)
}

func (cmd *startCmd) parseAgent() (compare.Agent, error) {
	if cmd.agent == "" {
		return compare.Agent{}, fmt.Errorf("choose an agent with %s: one of %s, or name=command",
			names.Flag(names.Agent), strings.Join(codingagent.Names(), ", "))
	}
	agent, err := compare.ParseAgent(cmd.agent)
	if err != nil {
		return agent, err
	}
	signIns := slices.Concat(cmd.passEnv, cmd.provided)
	if missing := compare.MissingLogin(agent, signIns); len(missing) > 0 {
		_, _ = fmt.Fprintf(os.Stderr,
			"devsy: %s usually needs a sign-in; pass one with %s %s\n",
			agent.Name, names.Flag(names.PassEnv), strings.Join(missing, " or "))
	}
	if cmd.waitingExit != 0 {
		agent.WaitingExit = cmd.waitingExit
	}
	if cmd.loginExit != 0 {
		agent.LoginExit = cmd.loginExit
	}
	return agent, nil
}

func (c *client) started(ws string, state *agenttask.State) error {
	isJSON, err := c.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(os.Stdout, View{Workspace: ws, State: state})
	}
	target := shellescape.Quote(ws) + " " + shellescape.Quote(state.Name)
	_, _ = fmt.Fprintf(os.Stderr,
		"Task %s is running in %s. You can close this terminal.\n"+
			"  devsy agent status %s\n  devsy agent logs %s --follow\n",
		state.Name, ws, target, target)
	if !state.KeepsAwake && state.Active() {
		_, _ = fmt.Fprintln(os.Stderr,
			"Note: the workspace's idle timer is not held; an inactivity timeout may stop it.")
	}
	return nil
}

func readTask(task, file string) (string, error) {
	switch {
	case task != "" && file != "":
		return "", fmt.Errorf("use %s or %s, not both",
			names.Flag(names.Task), names.Flag(names.TaskFile))
	case task != "":
		return task, nil
	case file == "":
		return "", fmt.Errorf("say what to do with %s or %s",
			names.Flag(names.Task), names.Flag(names.TaskFile))
	}
	data, err := os.ReadFile(file) // #nosec G304 -- the file the user named
	if err != nil {
		return "", fmt.Errorf("read the task: %w", err)
	}
	return string(data), nil
}

func slug(task string) string {
	value := strings.Trim(slugPattern.ReplaceAllString(strings.ToLower(task), "-"), "-")
	if len(value) > slugLength {
		value = strings.Trim(value[:slugLength], "-")
	}
	if value == "" {
		return "task"
	}
	return value
}

func (c *client) watch(ctx context.Context, ws, name string, out io.Writer) error {
	return watchFollower(ctx, c.follower([2]string{ws, name}, out, true), nil)
}

func watchFollower(ctx context.Context, f *follower, result io.Writer) error {
	ctx, cancel := up.WithSignals(ctx)
	defer cancel()
	state, err := f.run(ctx)
	if errors.Is(err, context.Canceled) && result == nil {
		_, _ = fmt.Fprintln(os.Stderr, "\nStopped watching. The agent keeps working.")
		return nil
	}
	if err != nil {
		return err
	}
	if result != nil {
		if err := printJSON(result, View{Workspace: f.workspace, State: state}); err != nil {
			return err
		}
		if state.Status == agenttask.StatusDone {
			return nil
		}
	}
	return f.client.outcome(f.workspace, state)
}

func (c *client) outcome(ws string, state *agenttask.State) error {
	line := fmt.Sprintf("Task %s: %s", state.Name, describe(state))
	if state.Status == agenttask.StatusDone {
		_, _ = fmt.Fprintln(os.Stderr, line)
		return nil
	}
	if hint := c.hint(ws, state); hint != "" {
		line += "\n  " + hint
	}
	reason := clierr.CodeAgentTaskNotDone
	if state.Status == agenttask.StatusWaiting {
		reason = clierr.CodeAgentTaskWaiting
	}
	return &exitError{code: exitNotDone, text: line, reason: reason}
}
