package docker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
)

func (d *daemon) RunStream(
	ctx context.Context, id string, req StreamRequest,
) (provider.ExecResult, error) {
	return runEngineExec(ctx, d.newExecClient(), id, req)
}

func (d *daemon) newExecClient() *simExec {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.execClients++
	return &simExec{d: d}
}

type simExec struct {
	d      *daemon
	result provider.ExecResult
}

func (s *simExec) ContainerExecCreate(
	ctx context.Context, id string, opts container.ExecOptions,
) (container.ExecCreateResponse, error) {
	d := s.d
	args := append([]string{"exec", id}, opts.Env...)
	args = append(append(args, "--"), opts.Cmd...)
	_, before, once := d.enter(args)
	if before != nil {
		before(args)
	}
	if once != nil {
		once()
	}
	if err := ctx.Err(); err != nil {
		return container.ExecCreateResponse{}, err
	}
	if d.execFailAt == verbCreate {
		return container.ExecCreateResponse{}, errInjected
	}
	if err := d.checkExecTarget(id); err != nil {
		return container.ExecCreateResponse{}, err
	}
	if !validExecStreams(opts) {
		return container.ExecCreateResponse{}, errors.New("incorrect exec stream options")
	}
	return container.ExecCreateResponse{ID: "simulated-exec"}, nil
}

func validExecStreams(opts container.ExecOptions) bool {
	return !opts.Tty && !opts.AttachStdin && opts.AttachStdout && opts.AttachStderr
}

func (s *simExec) ContainerExecAttach(
	ctx context.Context, _ string, _ container.ExecAttachOptions,
) (types.HijackedResponse, error) {
	if s.d.execFailAt == "attach" {
		return types.HijackedResponse{}, errInjected
	}
	if run := s.d.takeExec(); run != nil {
		result, err := run(ctx)
		if err != nil && ctx.Err() == nil {
			return types.HijackedResponse{}, err
		}
		s.result = result
	}
	var frames bytes.Buffer
	_, _ = stdcopy.NewStdWriter(&frames, stdcopy.Stdout).Write(s.result.Stdout)
	_, _ = stdcopy.NewStdWriter(&frames, stdcopy.Stderr).Write(s.result.Stderr)
	conn, peer := net.Pipe()
	_ = peer.Close()
	return types.HijackedResponse{Conn: conn, Reader: bufio.NewReader(&frames)}, nil
}

func (s *simExec) ContainerExecInspect(context.Context, string) (container.ExecInspect, error) {
	if s.d.execFailAt == verbInspect {
		return container.ExecInspect{}, errInjected
	}
	if s.d.execFailAt == "not started" {
		return container.ExecInspect{ExitCode: 126}, nil
	}
	return container.ExecInspect{ExitCode: s.result.ExitCode, Pid: 42}, nil
}

func (d *daemon) takeExec() func(context.Context) (provider.ExecResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	run := d.exec
	d.exec = nil
	return run
}

func isRunningInspect(args []string) bool {
	return len(args) == 4 && slices.Equal(args[:3], []string{flagFormat, runningFormat, "--"})
}

func (d *daemon) inspectRunning(id string) ([]byte, error) {
	o, ok := d.find(kindWorkspace, id)
	if !ok {
		return nil, errNoSuchObject
	}
	return strconv.AppendBool(nil, o.began != 0 && !o.exited), nil
}

func (d *daemon) checkExecTarget(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	o, ok := d.find(kindWorkspace, id)
	if !ok || o.labels[provider.LabelRole] != provider.RoleWorkspace || o.began == 0 || o.exited {
		return errors.New("exec target is not a running workspace")
	}
	return nil
}
