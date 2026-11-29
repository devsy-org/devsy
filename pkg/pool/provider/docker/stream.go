package docker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"

	hostdocker "github.com/devsy-org/devsy/pkg/docker"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
)

var openExecClient = newExecClient

// StreamRequest holds the engine command, environment and output limits.
type StreamRequest struct {
	Argv      []string
	Env       []string
	MaxStdout int
	MaxStderr int
}

// StreamRunner is the optional Runner extension needed by Provider.Exec.
// Like Runner, it must close the client on context cancellation and return
// ctx.Err(). Its result can include partial output in that case.
type StreamRunner interface {
	RunStream(ctx context.Context, id string, req StreamRequest) (provider.ExecResult, error)
}

// RunStream uses the Docker Engine to run the command and read its exit code.
func (CLI) RunStream(
	ctx context.Context, id string, req StreamRequest,
) (result provider.ExecResult, err error) {
	cli, err := openExecClient(ctx)
	if err != nil {
		return provider.ExecResult{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = cli.Abort() })
	defer stop()
	defer func() {
		closeErr := closeExecClient(ctx, cli)
		if closeErr != nil {
			result.ExitCode = 0
			err = errors.Join(err, closeErr)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			result.ExitCode, err = 0, ctxErr
		}
	}()
	return runEngineExec(ctx, cli, id, req)
}

func closeExecClient(ctx context.Context, cli *hostdocker.Client) error {
	if ctx.Err() != nil {
		return cli.Abort()
	}
	return cli.Close()
}

func newExecClient(ctx context.Context) (*hostdocker.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := exec.LookPath("docker")
	if err != nil {
		return nil, err
	}
	invocation, err := hostdocker.NewDockerInvocation(&hostdocker.DockerHelper{DockerCommand: path})
	if err != nil {
		return nil, err
	}
	return hostdocker.NewClientWithInvocation(ctx, invocation)
}

type execClient interface {
	ContainerExecCreate(
		context.Context,
		string,
		container.ExecOptions,
	) (container.ExecCreateResponse, error)
	ContainerExecAttach(
		context.Context,
		string,
		container.ExecAttachOptions,
	) (types.HijackedResponse, error)
	ContainerExecInspect(context.Context, string) (container.ExecInspect, error)
}

func runEngineExec(
	ctx context.Context, cli execClient, id string, req StreamRequest,
) (provider.ExecResult, error) {
	created, err := cli.ContainerExecCreate(ctx, id, container.ExecOptions{
		Cmd: req.Argv, Env: req.Env, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return provider.ExecResult{}, &CommandError{Command: "exec create", Err: err}
	}
	attached, err := cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return provider.ExecResult{}, &CommandError{Command: "exec attach", Err: err}
	}
	result, err := readExecOutput(ctx, attached, req)
	if err != nil {
		return result, err
	}
	state, err := cli.ContainerExecInspect(ctx, created.ID)
	if err != nil {
		return result, &CommandError{Command: "exec inspect", Err: err}
	}
	// Some engines report a start failure in the upgraded stream, then
	// expose an inspect record without ever assigning a process ID.
	if state.Running || state.Pid <= 0 {
		return result, errors.New("docker exec inspect did not report a completed process")
	}
	result.ExitCode = state.ExitCode
	return result, nil
}

func readExecOutput(
	ctx context.Context, attached types.HijackedResponse, req StreamRequest,
) (provider.ExecResult, error) {
	defer attached.Close()
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	out := &tailBuffer{limit: provider.ClampExecOutputCap(req.MaxStdout)}
	stderr := &tailBuffer{limit: provider.ClampExecOutputCap(req.MaxStderr)}
	err := copyExecFrames(attached.Reader, out, stderr)
	result := provider.ExecResult{
		Stdout: out.bytes(), StdoutTruncated: out.truncated,
		Stderr: stderr.bytes(), StderrTruncated: stderr.truncated,
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, ctxErr
	}
	if err != nil {
		return result, &CommandError{Command: "exec stream", Err: err}
	}
	return result, nil
}

const execFrameHeaderSize = 8

func copyExecFrames(src io.Reader, stdout, stderr io.Writer) error {
	var header [execFrameHeaderSize]byte
	for {
		n, err := io.ReadFull(src, header[:])
		if errors.Is(err, io.EOF) {
			if n == 0 {
				return nil
			}
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		dst, err := execFrameWriter(header[0], stdout, stderr)
		if err != nil {
			return err
		}
		if _, err := io.CopyN(dst, src, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
}

func execFrameWriter(kind byte, stdout, stderr io.Writer) (io.Writer, error) {
	switch kind {
	case 0, 1:
		return stdout, nil
	case 2:
		return stderr, nil
	default:
		return nil, fmt.Errorf("unexpected Docker exec stream type %d", kind)
	}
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
