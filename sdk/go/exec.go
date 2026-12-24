package devsy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

type Command struct {
	Args   []string
	Dir    string
	Env    map[string]string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func quote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func (cmd Command) script() (string, error) {
	if len(cmd.Args) == 0 {
		return "", errors.New("a command is required")
	}
	var script strings.Builder
	if cmd.Dir != "" {
		script.WriteString("cd -- " + quote(cmd.Dir) + " && ")
	}
	script.WriteString("exec")
	if len(cmd.Env) > 0 {
		script.WriteString(" env")
		for _, key := range slices.Sorted(maps.Keys(cmd.Env)) {
			if !envKey.MatchString(key) {
				return "", fmt.Errorf("invalid environment variable name %q", key)
			}
			script.WriteString(" " + quote(key+"="+cmd.Env[key]))
		}
	}
	for _, arg := range cmd.Args {
		script.WriteString(" " + quote(arg))
	}
	return script.String(), nil
}

func (c *Client) sshArgs(name string, extra ...string) []string {
	args := []string{cmdWorkspace, "ssh", name, "--no-start"}
	if !c.opts.ShareHostCredentials {
		args = append(args, "--agent-forwarding=false", "--start-services=false")
	}
	return append(args, extra...)
}

func (c *Client) Exec(ctx context.Context, name string, cmd Command) error {
	if err := checkName(name); err != nil {
		return err
	}
	script, err := cmd.script()
	if err != nil {
		return err
	}
	stdout, stderr := cmd.Stdout, cmd.Stderr
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	_, err = c.run(ctx, invocation{
		args:   c.sshArgs(name, "--command="+script),
		stdin:  cmd.Stdin,
		stdout: stdout,
		stderr: stderr,
	})
	return err
}

func (c *Client) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	err := c.Exec(ctx, name, Command{Args: args, Stdout: &stdout, Stderr: &stderr})
	var exit *ExitError
	if errors.As(err, &exit) && stderr.Len() > 0 {
		return stdout.Bytes(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), err
}

func (c *Client) Terminal(ctx context.Context, name string) (*exec.Cmd, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	args := c.sshArgs(name)
	args = append([]string{c.credentialsFlag()}, args...)
	if c.opts.Context != "" {
		args = append([]string{"--context=" + c.opts.Context}, args...)
	}
	if c.opts.Home != "" {
		args = append([]string{"--home=" + c.opts.Home}, args...)
	}
	cmd := c.plain(ctx, args...)
	return cmd, nil
}
