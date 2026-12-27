package workspacemove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/docker/cli/cli/connhelper/commandconn"
)

type Pipes struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

type Runner func(ctx context.Context, command string, pipes Pipes) error

type Dialer func(ctx context.Context, command string) (net.Conn, error)

type Host struct {
	Name       string   `json:"name"`
	DockerHost string   `json:"dockerHost,omitempty"`
	Remote     bool     `json:"remote,omitempty"`
	Docker     []string `json:"docker,omitempty"`
	Env        []string `json:"env,omitempty"`

	Exec Runner `json:"-"`
	Dial Dialer `json:"-"`
}

var ErrStreamCut = errors.New("stream cut")

var errNoChannel = errors.New("no connection to the machine")

func (h Host) Run(ctx context.Context, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	if err := h.run(ctx, args, Pipes{Stdout: &stdout, Stderr: &stderr}); err != nil {
		return stdout.String(), h.failure(args, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (h Host) Exists(ctx context.Context, kind, name string) bool {
	_, err := h.Run(ctx, kind, "inspect", name)
	return err == nil
}

func (h Host) Shell(ctx context.Context, script string) (string, error) {
	if h.Exec == nil {
		return "", fmt.Errorf("%s: %w", h.Name, errNoChannel)
	}
	var stdout, stderr bytes.Buffer
	if err := h.Exec(ctx, script, Pipes{Stdout: &stdout, Stderr: &stderr}); err != nil {
		return "", fmt.Errorf("%s: %v: %s", h.Name, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (h Host) FileExists(ctx context.Context, file string) (bool, error) {
	if !h.Remote {
		_, err := os.Stat(file)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	out, err := h.Shell(ctx, "if [ -e "+quote(file)+" ]; then echo yes; else echo no; fi")
	if err != nil {
		return false, err
	}
	if out != "yes" && out != "no" {
		return false, fmt.Errorf("%s: could not tell whether %s exists", h.Name, file)
	}
	return out == "yes", nil
}

func (h Host) ReadFile(ctx context.Context, file string) ([]byte, error) {
	if !h.Remote {
		return os.ReadFile(filepath.Clean(file))
	}
	if h.Exec == nil {
		return nil, errNoChannel
	}
	var stdout, stderr bytes.Buffer
	err := h.Exec(ctx, "cat -- "+quote(file), Pipes{Stdout: &stdout, Stderr: &stderr})
	if err != nil {
		return nil, fmt.Errorf("%s: read %s: %v: %s", h.Name, file, err, stderr.String())
	}
	return stdout.Bytes(), nil
}

func (h Host) WriteFile(ctx context.Context, file string, data []byte) error {
	if !h.Remote {
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			return err
		}
		return os.WriteFile(file, data, 0o600)
	}
	if h.Exec == nil {
		return errNoChannel
	}
	script := fmt.Sprintf("umask 077 && mkdir -p -- %s && cat > %s",
		quote(path.Dir(file)), quote(file))
	var stderr bytes.Buffer
	err := h.Exec(ctx, script,
		Pipes{Stdin: bytes.NewReader(data), Stdout: io.Discard, Stderr: &stderr})
	if err != nil {
		return fmt.Errorf("%s: write %s: %v: %s", h.Name, file, err, stderr.String())
	}
	return nil
}

func (h Host) RemoveFile(ctx context.Context, file string) error {
	if !h.Remote {
		err := os.Remove(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_, err := h.Shell(ctx, "rm -f -- "+quote(file))
	return err
}

func (h Host) failure(args []string, err error, stderr string) error {
	return fmt.Errorf(
		"%s: docker %s: %v: %s",
		h.Name, strings.Join(args, " "), err, strings.TrimSpace(stderr),
	)
}

func (h Host) run(ctx context.Context, args []string, pipes Pipes) error {
	if h.Remote {
		if h.Exec == nil {
			return errNoChannel
		}
		return h.Exec(ctx, h.remoteCommand(args), pipes)
	}
	//nolint:gosec // the provider's docker and arguments built by the move
	cmd := exec.CommandContext(ctx, h.localDocker(), args...)
	cmd.Env = append(os.Environ(), h.Env...)
	if h.DockerHost != "" {
		cmd.Env = append(cmd.Env, "DOCKER_HOST="+h.DockerHost)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pipes.Stdin, pipes.Stdout, pipes.Stderr
	return cmd.Run()
}

func (h Host) localDocker() string {
	if len(h.Docker) == 0 {
		return "docker"
	}
	return h.Docker[0]
}

func (h Host) remoteCommand(args []string) string {
	docker := h.Docker
	if len(docker) == 0 {
		docker = []string{"docker"}
	}
	return shellescape.QuoteCommand(append(append([]string{}, docker...), args...))
}

func (h Host) dial(ctx context.Context) (net.Conn, error) {
	args := []string{"system", "dial-stdio"}
	if h.Remote {
		if h.Dial == nil {
			return nil, errNoChannel
		}
		return h.Dial(ctx, h.remoteCommand(args))
	}
	if h.DockerHost != "" {
		args = append([]string{"--host", h.DockerHost}, args...)
	}
	if len(h.Env) == 0 {
		return commandconn.New(ctx, h.localDocker(), args...)
	}
	if runtime.GOOS != "windows" {
		return commandconn.New(ctx, "env", append(append(slices.Clip(h.Env),
			h.localDocker()), args...)...)
	}
	flags, err := dockerFlags(h.Env, h.DockerHost)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", h.Name, err)
	}
	return commandconn.New(ctx, h.localDocker(), append(flags, args...)...)
}

func dockerFlags(env []string, host string) ([]string, error) {
	var flags []string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch {
		case key == "DOCKER_HOST" && value == host:
		case key == "DOCKER_CONTEXT":
			flags = append(flags, "--context", value)
		case key == "DOCKER_CONFIG":
			flags = append(flags, "--config", value)
		case os.Getenv(key) != value:
			return nil, fmt.Errorf("set %s in the environment to move on Windows", key)
		}
	}
	return flags, nil
}

type StreamResult struct {
	Bytes  int64
	SHA256 string
}

type streamEnd struct {
	host Host
	args []string
}

type countingWriter struct {
	w       io.Writer
	written int64
	limit   int64
	broken  bool
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.limit > 0 && c.written+int64(len(p)) > c.limit {
		n, _ := c.w.Write(p[:max(c.limit-c.written, 0)])
		c.written += int64(n)
		return n, ErrStreamCut
	}
	n, err := c.w.Write(p)
	c.broken = c.broken || err != nil
	c.written += int64(n)
	return n, err
}

type transfer struct {
	sink               *countingWriter
	hasher             hash.Hash
	srcErr, dstErr     bytes.Buffer
	srcFailed, dstFail error
}

func stream(ctx context.Context, from, to streamEnd, cutAfter int64) (StreamResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	reader, writer := io.Pipe()
	t := &transfer{hasher: sha256.New()}
	t.sink = &countingWriter{w: io.MultiWriter(writer, t.hasher), limit: cutAfter}

	sent := make(chan error, 1)
	go func() {
		err := from.host.run(ctx, from.args, Pipes{Stdout: t.sink, Stderr: &t.srcErr})
		if err != nil {
			cancel()
		}
		_ = writer.CloseWithError(err)
		sent <- err
	}()

	t.dstFail = to.host.run(
		ctx, to.args, Pipes{Stdin: reader, Stdout: io.Discard, Stderr: &t.dstErr},
	)
	_ = reader.CloseWithError(io.ErrClosedPipe)
	t.srcFailed = <-sent

	result := StreamResult{Bytes: t.sink.written, SHA256: hex.EncodeToString(t.hasher.Sum(nil))}
	return result, t.failure(from, to)
}

func (t *transfer) failure(from, to streamEnd) error {
	switch {
	case t.srcFailed != nil && t.sink.limit > 0 && t.sink.written >= t.sink.limit:
		return fmt.Errorf("copy %s to %s: %w", from.host.Name, to.host.Name, ErrStreamCut)
	case t.srcFailed != nil && (!t.sink.broken || t.dstFail == nil):
		return from.host.failure(from.args, t.srcFailed, t.srcErr.String())
	case t.dstFail != nil:
		return to.host.failure(to.args, t.dstFail, t.dstErr.String())
	}
	return nil
}
