package agent

import (
	"context"
	"io"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
)

type Tasks struct {
	client *client
	flags  *flags.GlobalFlags
}

type TaskRef struct {
	Workspace string
	Name      string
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
}

type KeepRequest struct {
	TaskRef
	Branch string
	Source string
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
	view.State, err = t.client.request(ctx, in.Workspace, "start", request)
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

func (t *Tasks) Answer(
	ctx context.Context,
	ref TaskRef,
	answer string,
	passEnv []string,
) (View, error) {
	view := View{Workspace: ref.Workspace}
	if _, err := t.client.heldKeys(ref.Workspace, passEnv); err != nil {
		return view, err
	}
	env, err := batch.PassedEnv(passEnv)
	if err != nil {
		return view, err
	}
	view.State, err = t.client.request(ctx, ref.Workspace, "continue",
		agenttask.Request{Name: ref.Name, Env: env, Answer: answer})
	return view, err
}

func (t *Tasks) Diff(ctx context.Context, ref TaskRef, out io.Writer) error {
	return t.client.diff(ctx, [2]string{ref.Workspace, ref.Name}, out)
}

func (t *Tasks) Keep(ctx context.Context, in KeepRequest) (View, error) {
	return t.client.kept(ctx, [2]string{in.Workspace, in.Name}, in.Branch, in.Source)
}
