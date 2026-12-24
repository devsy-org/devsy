package devsy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBinary = "devsy"
	waitDelay     = 10 * time.Second
)

type Options struct {
	Binary               string
	Home                 string
	Context              string
	Env                  []string
	ShareHostCredentials bool
}

type Client struct {
	binary string
	opts   Options
}

func New(opts Options) (*Client, error) {
	name := opts.Binary
	if name == "" {
		name = defaultBinary
	}
	binary, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("find the devsy CLI: %w", err)
	}
	return &Client{binary: binary, opts: opts}, nil
}

func (c *Client) Version(ctx context.Context) (string, error) {
	cmd := c.plain(ctx, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read the devsy CLI version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

var workspaceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func checkName(name string) error {
	if !workspaceName.MatchString(name) {
		return fmt.Errorf(
			"invalid workspace name %q: use lowercase letters, digits and dashes",
			name,
		)
	}
	return nil
}

func (c *Client) plain(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.binary, args...) //nolint:gosec // the caller chooses the CLI
	cmd.Env = c.opts.Env
	cmd.WaitDelay = waitDelay
	return cmd
}

func (c *Client) credentialsFlag() string {
	return "--no-host-credentials=" + strconv.FormatBool(!c.opts.ShareHostCredentials)
}

type invocation struct {
	provider string
	args     []string
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
}

func (c *Client) command(ctx context.Context, inv invocation) *exec.Cmd {
	args := []string{"--result-format=json", "--no-status", "--log-format=json"}
	if inv.stderr == nil {
		args = append(args, "--log-level=error")
	}
	if c.opts.Context != "" {
		args = append(args, "--context="+c.opts.Context)
	}
	if c.opts.Home != "" {
		args = append(args, "--home="+c.opts.Home)
	}
	if inv.provider != "" {
		args = append(args, "--provider="+inv.provider)
	}
	args = append(args, c.credentialsFlag())
	cmd := c.plain(ctx, append(args, inv.args...)...)
	cmd.Stdin = inv.stdin
	return cmd
}

func (c *Client) run(ctx context.Context, inv invocation) ([]byte, error) {
	cmd := c.command(ctx, inv)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if inv.stdout != nil {
		cmd.Stdout = inv.stdout
	}
	stderr := &envelopeFilter{out: inv.stderr}
	cmd.Stderr = stderr
	runErr := cmd.Run()
	reported := stderr.finish()
	if runErr == nil || errors.Is(runErr, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		return stdout.Bytes(), nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return stdout.Bytes(), ctxErr
	}
	var exit *exec.ExitError
	if !errors.As(runErr, &exit) {
		return stdout.Bytes(), fmt.Errorf("run the devsy CLI: %w", runErr)
	}
	if reported == nil {
		reported = lastEnvelope(stdout.Bytes(), "error")
	}
	return stdout.Bytes(), toError(reported, exit.ExitCode(), stderr.tail())
}

func lastEnvelope(out []byte, kind string) *envelope {
	lines := bytes.Split(out, []byte("\n"))
	for _, line := range slices.Backward(lines) {
		var env envelope
		if json.Unmarshal(line, &env) == nil && env.Kind == kind {
			return &env
		}
	}
	return nil
}
