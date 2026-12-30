package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const (
	pollWait     = 20 * time.Second
	retryFirst   = time.Second
	retryLongest = 10 * time.Second
	callTimeout  = 90 * time.Second
)

var (
	errOldHelper   = errors.New("the helper inside this workspace is older than this feature")
	errUnreachable = errors.New("no connection")
	errMore        = errors.New("more output to come")
)

type executor interface {
	Exec(ctx context.Context, id string, streams batch.Streams) error
}

type client struct {
	flags      *flags.GlobalFlags
	context    string
	workspaces executor
	setup      cliflags.SetupGate
	helper     string
}

func newClient(globalFlags *flags.GlobalFlags) (*client, error) {
	devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
	if err != nil {
		return nil, err
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the devsy program: %w", err)
	}
	global := []string{names.FlagValue(names.Context, devsyConfig.DefaultContext)}
	if globalFlags.Provider != "" {
		global = append(global, names.FlagValue(names.Provider, globalFlags.Provider))
	}
	return &client{
		flags:      globalFlags,
		context:    devsyConfig.DefaultContext,
		workspaces: batch.CLIWorkspaces{Binary: binary, Global: global},
		helper:     config.ContainerDevsyHelperLocation,
	}, nil
}

func (c *client) jsonMode() (bool, error) {
	mode, err := output.ResolveMode(c.flags.ResultFormat)
	return mode == output.ModeJSON, err
}

type call struct {
	workspace string
	stdin     string
	args      []string
}

func (c *client) script(request call) string {
	var b strings.Builder
	b.WriteString("exec " + c.helper + " internal agent-task")
	for _, arg := range request.args {
		b.WriteString(" '" + strings.ReplaceAll(arg, "'", `'\''`) + "'")
	}
	if request.stdin == "" {
		b.WriteString(" </dev/null\n")
		return b.String()
	}
	b.WriteString(" <<'DEVSY_AGENT_TASK_REQUEST'\n" + request.stdin +
		"\nDEVSY_AGENT_TASK_REQUEST\n")
	return b.String()
}

func (c *client) raw(ctx context.Context, request call, stdout io.Writer) error {
	var stderr bytes.Buffer
	err := c.workspaces.Exec(ctx, request.workspace, batch.Streams{
		Script: c.script(request), Stdout: stdout, Stderr: &stderr,
		SetupRun: c.setup.Run, SetupTimeout: c.setup.Timeout,
	})
	if err == nil {
		return nil
	}
	text := strings.TrimSpace(stderr.String())
	if c.setup.Run != "" && text != "" {
		return fmt.Errorf("start with required setup: %s", setupFailure(text))
	}
	return explain(request.workspace, text, err)
}

func setupFailure(text string) string {
	line := text[strings.LastIndexByte(text, '\n')+1:]
	var reply devcconfig.ErrorEnvelope
	if json.Unmarshal([]byte(line), &reply) == nil && reply.Kind == devcconfig.KindError &&
		reply.Message != "" {
		text = reply.Message
		if reply.Hint != "" {
			text += "\n" + reply.Hint
		}
	}
	return batch.Printable(lastLines(text, 3))
}

func explain(workspace, text string, err error) error {
	missing := strings.Contains(text, "not available inside a workspace") ||
		strings.Contains(text, "unknown command")
	code := exitcode.Success
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	}
	switch {
	case code == exitcode.Retryable:
		return fmt.Errorf("%w: %s", clierr.ErrWorkspaceNotFound, workspace)
	case missing && strings.Contains(text, "agent-task"):
		return fmt.Errorf("%w; run 'devsy workspace up %s' to update it", errOldHelper, workspace)
	case strings.Contains(text, "is not running"):
		return fmt.Errorf(
			"%w: %w: %s; start it with 'devsy workspace up %s'. "+
				"A task that was working when it stopped can then be resumed",
			errUnreachable,
			clierr.ErrWorkspaceNotRunning,
			workspace,
			workspace,
		)
	case text == "":
		text = err.Error()
	}
	return fmt.Errorf("%w: reach workspace %s: %s",
		errUnreachable, workspace, batch.Printable(lastLines(text, 3)))
}

func lastLines(text string, count int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return strings.Join(lines, "\n")
}

func (c *client) call(
	ctx context.Context,
	workspace, stdin string,
	args ...string,
) (*agenttask.Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout+c.setup.Timeout)
	defer cancel()
	var stdout bytes.Buffer
	execErr := c.raw(ctx, call{workspace: workspace, stdin: stdin, args: args}, &stdout)
	reply, err := agenttask.ReadReply(stdout.Bytes())
	if errors.Is(err, agenttask.ErrNoReply) && execErr != nil {
		return nil, execErr
	}
	return reply, err
}

func (c *client) request(
	ctx context.Context,
	workspace, verb string,
	request agenttask.Request,
) (*agenttask.State, error) {
	if verb == "continue" && request.QuestionID != "" {
		verb = agenttask.GuardedContinue
	}
	encoded, err := agenttask.EncodeRequest(request)
	if err != nil {
		return nil, err
	}
	reply, err := c.call(ctx, workspace, encoded, verb)
	if verb == agenttask.GuardedContinue && errors.Is(err, agenttask.ErrNoReply) {
		return nil, fmt.Errorf(
			"%w; run 'devsy workspace up %s' to update it",
			errOldHelper,
			workspace,
		)
	}
	if err != nil {
		return nil, err
	}
	return reply.State, nil
}

func (c *client) named(
	ctx context.Context,
	workspace, verb, name string,
) (*agenttask.State, error) {
	args := []string{verb}
	if name != "" {
		args = append(args, name)
	}
	reply, err := c.call(ctx, workspace, "", args...)
	if err != nil {
		return nil, err
	}
	return reply.State, nil
}

func (c *client) discard(ctx context.Context, ref TaskRef, reviewID string) error {
	var state *agenttask.State
	var err error
	if reviewID == "" {
		state, err = c.named(ctx, ref.Workspace, "discard", ref.Name)
	} else {
		state, err = c.discardReviewed(ctx, ref, reviewID)
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(os.Stderr,
		"The discarded result can be recovered inside the workspace from %s\n",
		agenttask.DiscardedRef(state.Name))
	return c.print(os.Stdout, []View{{Workspace: ref.Workspace, State: state}})
}

func (c *client) discardReviewed(
	ctx context.Context,
	ref TaskRef,
	reviewID string,
) (*agenttask.State, error) {
	reply, err := c.call(ctx, ref.Workspace, "", agenttask.GuardedDiscard,
		ref.Name, names.FlagValue(names.ReviewID, reviewID))
	if errors.Is(err, agenttask.ErrNoReply) {
		return nil, fmt.Errorf(
			"%w; run 'devsy workspace up %s' to update it",
			errOldHelper,
			ref.Workspace,
		)
	}
	if err != nil {
		return nil, err
	}
	if reply.State == nil || reply.State.Name != ref.Name || !reply.State.Discarded {
		return nil, errors.New("workspace did not confirm discard for the requested task")
	}
	return reply.State, nil
}

func (c *client) list(ctx context.Context, workspace string) ([]*agenttask.State, error) {
	reply, err := c.call(ctx, workspace, "", "status")
	if err != nil {
		return nil, err
	}
	if reply.Tasks == nil {
		return []*agenttask.State{}, nil
	}
	return reply.Tasks, nil
}

type follower struct {
	client    *client
	workspace string
	name      string
	out       io.Writer
	untilDone bool
	retry     bool
	offset    int64
	delay     time.Duration
	warned    bool
}

func (c *client) follow(
	ctx context.Context,
	target [2]string,
	out io.Writer,
	untilDone bool,
) (*agenttask.State, error) {
	return c.follower(target, out, untilDone).run(ctx)
}

func (c *client) follower(target [2]string, out io.Writer, untilDone bool) *follower {
	return &follower{
		client: c, workspace: target[0], name: target[1],
		out: out, untilDone: untilDone, delay: retryFirst,
	}
}

func (f *follower) run(ctx context.Context) (*agenttask.State, error) {
	for {
		state, err := f.step(ctx)
		if !errors.Is(err, errMore) {
			return state, err
		}
	}
}

func (f *follower) args() []string {
	args := []string{"poll", "--offset", strconv.FormatInt(f.offset, 10)}
	if f.untilDone {
		args = append(args, "--wait", pollWait.String())
	}
	if f.name != "" {
		args = append(args, f.name)
	}
	return args
}

func (f *follower) step(ctx context.Context) (*agenttask.State, error) {
	reply, err := f.client.call(ctx, f.workspace, "", f.args()...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, f.lost(ctx, err)
	}
	if f.warned {
		_, _ = fmt.Fprintln(os.Stderr, "devsy: connected again")
	}
	f.delay, f.warned = retryFirst, false
	poll := reply.Poll
	f.name, f.offset = poll.State.Name, poll.Offset
	if f.out == nil {
		f.offset = poll.State.OutputBytes
	} else {
		_, _ = f.out.Write(poll.Data)
	}
	if poll.State.OutputBytes > f.offset || (f.untilDone && poll.State.Active()) {
		return nil, errMore
	}
	return poll.State, nil
}

func (f *follower) lost(ctx context.Context, err error) error {
	if (!f.untilDone && !f.retry) || !retryable(err) {
		return err
	}
	if !f.warned {
		_, _ = fmt.Fprintf(os.Stderr,
			"devsy: lost the connection (%v); the agent keeps working, retrying\n", err)
		f.warned = true
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(f.delay):
	}
	f.delay = min(f.delay*2, retryLongest)
	return errMore
}

func retryable(err error) bool {
	return errors.Is(err, errUnreachable)
}
