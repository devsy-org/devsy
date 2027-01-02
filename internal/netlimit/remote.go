package netlimit

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"path"
	"strings"
)

// Execute runs a shell command on the machine a workspace is on.
type Execute func(
	ctx context.Context,
	command string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error

// Remote runs Docker on another machine.
type Remote struct {
	Path string
	Exec Execute
}

func (r Remote) Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	words := []string{shellQuote(cmp.Or(r.Path, "docker"))}
	for _, arg := range args {
		words = append(words, shellQuote(arg))
	}
	stdout := &cappedBuffer{limit: outputLimit}
	stderr := &cappedBuffer{limit: outputLimit}
	if err := r.Exec(ctx, strings.Join(words, " "), stdin, stdout, stderr); err != nil {
		return stdout.Bytes(), fmt.Errorf("docker %s on the remote machine: %w: %s",
			args[0], err, bytes.TrimSpace(stderr.Bytes()))
	}
	if args[0] == "logs" {
		return append(stdout.Bytes(), stderr.Bytes()...), nil
	}
	return stdout.Bytes(), nil
}

func (r Remote) output(ctx context.Context, command string) (string, error) {
	stdout := &cappedBuffer{limit: outputLimit}
	stderr := &cappedBuffer{limit: outputLimit}
	if err := r.Exec(ctx, command, nil, stdout, stderr); err != nil {
		return "", fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return strings.TrimRight(string(stdout.Bytes()), "\n"), nil
}

func (r Remote) resolve(ctx context.Context, source string) (string, error) {
	return r.output(ctx, "readlink -e -- "+shellQuote(source))
}

func (r Remote) clean(source string) string { return path.Clean(source) }

func (r Remote) parent(source string) string { return path.Dir(source) }

func (r Remote) isAbs(source string) bool { return path.IsAbs(source) }

func (r Remote) key(source string) string { return path.Clean(source) }

func (r Remote) sockets(ctx context.Context) ([]string, error) {
	found, err := r.output(ctx, `printf '%s\n%s\n' "$HOME" "$DOCKER_HOST"`)
	if err != nil {
		return nil, err
	}
	home, host, _ := strings.Cut(found, "\n")
	return socketsOf(home, host), nil
}
