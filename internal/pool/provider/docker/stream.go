package docker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"slices"
	"syscall"

	hostdocker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/pool/provider"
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
	Stdin     []byte
	Output    func(stream string, data []byte)
}

// StreamRunner is the optional Runner extension needed by Provider.Exec.
// It must close the client on cancellation. If the exit was not confirmed,
// it returns ctx.Err() and may include partial output.
type StreamRunner interface {
	RunStream(ctx context.Context, id string, req StreamRequest) (provider.ExecResult, error)
}

// RunStream runs the command and reads its exit code and output tails.
func (CLI) RunStream(
	ctx context.Context, id string, req StreamRequest,
) (result provider.ExecResult, err error) {
	if len(req.Stdin) > provider.MaxExecStdin {
		return provider.ExecResult{}, provider.ErrInvalidExec
	}
	cli, err := openExecClient(ctx)
	if err != nil {
		return provider.ExecResult{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = cli.Abort() })
	defer stop()
	defer func() {
		closeErr := closeExecClient(ctx, cli)
		if ctxErr := ctx.Err(); ctxErr != nil {
			if err != nil {
				result.ExitCode, err = 0, ctxErr
			}
			return
		}
		if closeErr != nil {
			result.ExitCode = 0
			err = errors.Join(err, closeErr)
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
		Cmd: req.Argv, Env: req.Env, AttachStdin: len(req.Stdin) != 0,
		AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return provider.ExecResult{}, &CommandError{Command: "exec create", Err: err}
	}
	attached, err := cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return provider.ExecResult{}, &CommandError{Command: "exec attach", Err: err}
	}
	result, stdin, err := readExecStreams(ctx, attached, req)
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
	if err := stdin.failure(); err != nil {
		return result, err
	}
	result.ExitCode = state.ExitCode
	return result, nil
}

func readExecOutput(
	ctx context.Context, attached types.HijackedResponse, req StreamRequest,
) (provider.ExecResult, error) {
	out, _, err := readExecStreams(ctx, attached, req)
	return out, err
}

type execInputResult struct{ write, close error }

func (r execInputResult) failure() error {
	return errors.Join(stdinFailure("write", r.write), stdinFailure("close", r.close))
}

func readExecStreams(
	ctx context.Context, attached types.HijackedResponse, req StreamRequest,
) (provider.ExecResult, execInputResult, error) {
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	out := &tailBuffer{limit: provider.ClampExecOutputCap(req.MaxStdout)}
	stderr := &tailBuffer{limit: provider.ClampExecOutputCap(req.MaxStderr)}
	input := writeExecInput(attached, req.Stdin)
	err := copyExecFrames(
		attached.Reader,
		liveWriter{tail: out, stream: "stdout", output: req.Output},
		liveWriter{tail: stderr, stream: "stderr", output: req.Output},
	)
	attached.Close()
	var stdin execInputResult
	if input != nil {
		stdin = <-input
	}
	result := provider.ExecResult{
		Stdout: out.bytes(), StdoutTruncated: out.truncated,
		Stderr: stderr.bytes(), StderrTruncated: stderr.truncated,
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, stdin, ctxErr
	}
	if err != nil {
		return result, stdin, &CommandError{Command: "exec stream", Err: err}
	}
	return result, stdin, nil
}

type liveWriter struct {
	tail   *tailBuffer
	stream string
	output func(stream string, data []byte)
}

func (w liveWriter) Write(p []byte) (int, error) {
	if w.output != nil && len(p) > 0 {
		w.output(w.stream, slices.Clone(p))
	}
	return w.tail.Write(p)
}

func writeExecInput(attached types.HijackedResponse, stdin []byte) <-chan execInputResult {
	if len(stdin) == 0 {
		return nil
	}
	done := make(chan execInputResult, 1)
	go func() {
		n, err := attached.Conn.Write(stdin)
		if err == nil && n != len(stdin) {
			err = io.ErrShortWrite
		}
		done <- execInputResult{err, attached.CloseWrite()}
	}()
	return done
}

func stdinFailure(action string, err error) error {
	if err == nil || isStdinClosure(err) {
		return nil
	}
	return &CommandError{Command: "exec stdin " + action, Err: stdinErrorClass(err)}
}

func isStdinClosure(err error) bool {
	// On Darwin, a Unix socket can report ENOTCONN after the peer closes.
	for _, closed := range []error{
		io.ErrClosedPipe, net.ErrClosed, syscall.EPIPE, syscall.ECONNRESET, syscall.ENOTCONN,
	} {
		if errors.Is(err, closed) {
			return true
		}
	}
	for err != nil {
		switch err.Error() {
		case "use of closed network connection", "http: connection has been closed",
			"http: server closed idle connection", "net/http: server closed idle connection":
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func stdinErrorClass(err error) error {
	for _, class := range []error{io.ErrShortWrite, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, class) {
			return class
		}
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return errno
	}
	return errors.New("I/O failure")
}

const execFrameHeaderSize = 8

func copyExecFrames(src io.Reader, stdout, stderr io.Writer) error {
	var header [execFrameHeaderSize]byte
	for {
		n, err := io.ReadFull(src, header[:])
		if endsAtFrameBoundary(n, err) {
			return nil
		}
		if errors.Is(err, io.EOF) {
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

// A peer that closes with unread stdin resets the socket on Linux. Between
// frames that is an end of stream, and exec inspect still proves completion.
func endsAtFrameBoundary(n int, err error) bool {
	return n == 0 &&
		(errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) ||
			errors.Is(err, hostdocker.ErrDialStdioReset))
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
