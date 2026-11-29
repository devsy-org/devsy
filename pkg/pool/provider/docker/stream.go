package docker

import (
	"context"
	"errors"
	"os/exec"
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/provider"
)

// StreamLimits sets byte caps for the two output streams.
type StreamLimits struct {
	Stdout int
	Stderr int
}

// StreamRunner is the optional Runner extension needed by Provider.Exec.
// Like Runner, it must stop the client on context cancellation and return
// ctx.Err(). Its result can include partial output in that case.
type StreamRunner interface {
	RunStream(ctx context.Context, limits StreamLimits, args ...string) (provider.ExecResult, error)
}

// RunStream runs docker and captures the tail of each stream separately.
func (CLI) RunStream(
	ctx context.Context, limits StreamLimits, args ...string,
) (provider.ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return provider.ExecResult{}, err
	}
	path, err := exec.LookPath("docker")
	if err != nil {
		return provider.ExecResult{}, err
	}
	out := &tailBuffer{limit: provider.ClampExecOutputCap(limits.Stdout)}
	stderr := &tailBuffer{limit: provider.ClampExecOutputCap(limits.Stderr)}
	cmd := &exec.Cmd{
		Path:      path,
		Args:      append([]string{"docker"}, args...),
		Stdout:    out,
		Stderr:    stderr,
		WaitDelay: killWaitDelay,
	}
	runErr := runKilledOnDone(ctx, cmd)
	result := provider.ExecResult{
		Stdout: out.bytes(), StdoutTruncated: out.truncated,
		Stderr: stderr.bytes(), StderrTruncated: stderr.truncated,
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if exit, ok := errors.AsType[*exec.ExitError](runErr); ok {
		result.ExitCode = exit.ExitCode()
		return result, nil
	}
	if runErr != nil {
		return result, &CommandError{Command: "exec", Err: runErr}
	}
	return result, nil
}

// tailBuffer uses a ring once full, so a long stream never moves the retained
// bytes on each write.
type tailBuffer struct {
	data      []byte
	limit     int
	next      int
	truncated bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	fill := min(n, b.limit-len(b.data))
	b.data = append(b.data, p[:fill]...)
	p = p[fill:]
	if len(p) == 0 {
		return n, nil
	}
	b.truncated = true
	if len(p) >= b.limit {
		copy(b.data, p[len(p)-b.limit:])
		b.next = 0
		return n, nil
	}
	first := copy(b.data[b.next:], p)
	copy(b.data, p[first:])
	b.next = (b.next + len(p)) % b.limit
	return n, nil
}

func (b *tailBuffer) bytes() []byte {
	if b.next == 0 {
		return b.data
	}
	return slices.Concat(b.data[b.next:], b.data[:b.next])
}
