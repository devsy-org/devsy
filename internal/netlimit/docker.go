package netlimit

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/devsy-org/devsy/internal/docker"
)

type Docker interface {
	Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error)
}

type CLI struct{ Path string }

type HelperDocker struct{ Helper *docker.DockerHelper }

func (d HelperDocker) Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	out := &cappedBuffer{limit: outputLimit}
	err := d.Helper.Run(ctx, args, docker.Streams{Stdin: stdin, Stdout: out})
	return out.Bytes(), err
}

const outputLimit = 32 << 20

type cappedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buffer.Len()+len(p) > c.limit {
		return 0, errors.New("docker printed more than Devsy reads")
	}
	return c.buffer.Write(p)
}

func (c *cappedBuffer) Bytes() []byte { return c.buffer.Bytes() }

func (c CLI) Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	stdout := &cappedBuffer{limit: outputLimit}
	cmd := exec.CommandContext(ctx, cmp.Or(c.Path, "docker"), args...) // #nosec G204
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), fmt.Errorf("docker %s: %v: %s",
			args[0], err, strings.TrimSpace(stderr.String()))
	}
	if args[0] == "logs" {
		return append(stdout.Bytes(), stderr.Bytes()...), nil
	}
	return stdout.Bytes(), nil
}
