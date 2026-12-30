package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
)

type Tasks struct {
	client *client
	flags  *flags.GlobalFlags
}

type TaskRef struct {
	Workspace string
	Name      string
}

type AnswerRequest struct {
	TaskRef
	Answer     string
	QuestionID string
	PassEnv    []string
}

type StartRequest struct {
	Workspace   string
	Task        string
	Agent       string
	Name        string
	PassEnv     []string
	Timeout     time.Duration
	Replace     bool
	WaitingExit int
	LoginExit   int
	Setup       cliflags.SetupGate
}

type KeepRequest struct {
	TaskRef
	Branch   string
	Source   string
	ReviewID string
}

func Open(globalFlags *flags.GlobalFlags) (*Tasks, error) {
	c, err := newClient(globalFlags)
	if err != nil {
		return nil, err
	}
	return &Tasks{client: c, flags: globalFlags}, nil
}

func (t *Tasks) Start(ctx context.Context, in StartRequest) (View, error) {
	view := View{Workspace: in.Workspace}
	cmd := &startCmd{
		task: in.Task, agent: in.Agent, name: in.Name,
		passEnv: in.PassEnv, timeout: in.Timeout, replace: in.Replace,
		waitingExit: in.WaitingExit, loginExit: in.LoginExit,
	}
	var err error
	if cmd.provided, err = t.client.heldKeys(in.Workspace, in.PassEnv); err != nil {
		return view, err
	}
	request, err := cmd.request()
	if err != nil {
		return view, err
	}
	caller := *t.client
	caller.setup = in.Setup
	view.State, err = caller.request(ctx, in.Workspace, "start", request)
	if err != nil {
		return view, err
	}
	warnIdleShutdown(ctx, t.flags, in.Workspace)
	return view, nil
}

func (t *Tasks) Status(ctx context.Context, ref TaskRef) ([]View, error) {
	var args []string
	if ref.Workspace != "" {
		args = append(args, ref.Workspace)
		if ref.Name != "" {
			args = append(args, ref.Name)
		}
	}
	return t.client.views(ctx, args)
}

func (t *Tasks) Answer(ctx context.Context, in AnswerRequest) (View, error) {
	view := View{Workspace: in.Workspace}
	if err := checkAnswer(in.Answer); err != nil {
		return view, err
	}
	if _, err := t.client.heldKeys(in.Workspace, in.PassEnv); err != nil {
		return view, err
	}
	env, err := batch.PassedEnv(in.PassEnv)
	if err != nil {
		return view, err
	}
	view.State, err = t.client.request(ctx, in.Workspace, "continue", agenttask.Request{
		Name: in.Name, Env: env, Answer: in.Answer, QuestionID: in.QuestionID,
	})
	return view, err
}

func (t *Tasks) RecentOutput(
	ctx context.Context,
	ref TaskRef,
	limit int,
) (*agenttask.PollResult, error) {
	if limit <= 0 || ref.Name == "" {
		return nil, errors.New("recent output requires a task name and positive byte limit")
	}
	reply, err := t.client.call(
		ctx,
		ref.Workspace,
		"",
		"poll",
		"--offset",
		strconv.Itoa(-limit),
		ref.Name,
	)
	if err != nil {
		return nil, err
	}
	if reply.Poll == nil || reply.Poll.State == nil || reply.Poll.State.Name != ref.Name {
		return nil, errors.New("workspace did not return output for the requested task")
	}
	return reply.Poll, nil
}

func (t *Tasks) Diff(ctx context.Context, ref TaskRef, out io.Writer) error {
	return t.client.diff(ctx, [2]string{ref.Workspace, ref.Name}, out)
}

func (t *Tasks) Review(ctx context.Context, ref TaskRef) (*agenttask.Review, error) {
	if err := agenttask.ValidName(ref.Name); err != nil {
		return nil, err
	}
	reply, err := t.client.call(ctx, ref.Workspace, "", "review", ref.Name)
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
	r := reply.Review
	if r == nil || r.State == nil || r.State.Name != ref.Name {
		return nil, errors.New("workspace did not return a review for the requested task")
	}
	return r, nil
}

func (t *Tasks) Keep(ctx context.Context, in KeepRequest) (View, error) {
	return t.client.kept(ctx, in)
}
