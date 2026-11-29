package docker

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/devsy-org/devsy/pkg/pool/provider"
)

func (d *daemon) RunStream(
	ctx context.Context, limits StreamLimits, args ...string,
) (provider.ExecResult, error) {
	_, before, once := d.enter(args)
	if before != nil {
		before(args)
	}
	if once != nil {
		once()
	}
	if err := ctx.Err(); err != nil {
		return provider.ExecResult{}, err
	}
	if err := d.checkExecArgs(args); err != nil {
		return provider.ExecResult{}, err
	}
	var result provider.ExecResult
	var err error
	if run := d.takeExec(); run != nil {
		result, err = run(ctx)
	}
	out := tailBuffer{limit: limits.Stdout}
	stderr := tailBuffer{limit: limits.Stderr}
	_, _ = out.Write(result.Stdout)
	_, _ = stderr.Write(result.Stderr)
	result.Stdout, result.StdoutTruncated = out.bytes(), result.StdoutTruncated || out.truncated
	result.Stderr = stderr.bytes()
	result.StderrTruncated = result.StderrTruncated || stderr.truncated
	return result, err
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

func (d *daemon) checkExecArgs(args []string) error {
	i := slices.Index(args, "--")
	if i < 1 || i+2 >= len(args) || args[0] != "exec" {
		return errors.New("unexpected exec command")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	o, ok := d.find(kindWorkspace, args[i+1])
	if !ok || o.labels[provider.LabelRole] != provider.RoleWorkspace || o.began == 0 || o.exited {
		return errors.New("exec target is not a running workspace")
	}
	return nil
}
