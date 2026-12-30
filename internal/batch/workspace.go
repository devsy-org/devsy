package batch

import (
	"context"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	"github.com/devsy-org/devsy/internal/flags/names"
)

const interruptGrace = 15 * time.Second

type Workspaces interface {
	Up(ctx context.Context, request UpRequest) error
	Exec(ctx context.Context, id string, streams Streams) error
	Delete(ctx context.Context, id string, log io.Writer) error
}

type UpRequest struct {
	ID      string
	Dir     string
	Options Options
	Extra   []string
	Log     io.Writer
}

type Streams struct {
	Script       string
	Stdout       io.Writer
	Stderr       io.Writer
	SetupRun     string
	SetupTimeout time.Duration
}

type CLIWorkspaces struct {
	Binary string
	Global []string
}

func (c CLIWorkspaces) Up(ctx context.Context, request UpRequest) error {
	opts := request.Options
	args := []string{
		"workspace", "up", request.Dir,
		names.Flag(names.ID), request.ID,
		names.Flag(names.IDE), "none",
		names.Flag(names.WaitFor), string(setup.PhasePostCreate),
		names.FlagFalse(names.SSHConfigure),
	}
	if opts.Trusted {
		args = append(args, names.Flag(names.Trust))
	} else {
		args = append(args, names.Flag(names.RestrictHostAccess))
	}
	args = appendValue(args, names.DevContainer, opts.Devcontainer)
	args = appendValue(args, names.MachineProfile, opts.MachineProfile)
	args = appendValues(args, names.ProviderOption, opts.ProviderOptions)
	args = appendValues(args, names.Secret, opts.Secrets)
	args = appendValues(args, names.Env, opts.Env)
	args = append(args, request.Extra...)
	return c.run(ctx, Streams{Stdout: request.Log, Stderr: request.Log}, args...)
}

func (c CLIWorkspaces) Exec(ctx context.Context, id string, streams Streams) error {
	args := []string{
		"workspace",
		"exec",
		id,
		names.FlagValue(names.LogLevel, "error"),
		names.Flag(names.NoStatus),
	}
	if streams.SetupRun != "" {
		args = append(args, names.FlagValue(names.RequireSetup, streams.SetupRun),
			names.FlagValue(names.SetupTimeout, streams.SetupTimeout.String()))
	}
	return c.run(ctx, streams, append(args, "--", "sh", "-s")...)
}

func (c CLIWorkspaces) Delete(ctx context.Context, id string, log io.Writer) error {
	return c.run(ctx, Streams{Stdout: log, Stderr: log},
		"workspace", "delete", id,
		names.Flag(names.Force), names.Flag(names.IgnoreNotFound))
}

func (c CLIWorkspaces) run(ctx context.Context, streams Streams, args ...string) error {
	args = append([]string{
		names.FlagValue(names.ResultFormat, "plain"),
		names.FlagValue(names.LogFormat, "plain"),
	}, append(append([]string{}, c.Global...), args...)...)
	cmd := exec.CommandContext(ctx, c.Binary, args...) //nolint:gosec // runs this program again
	if streams.Script != "" {
		cmd.Stdin = stringReader(streams.Script)
	}
	cmd.Stdout, cmd.Stderr = streams.Stdout, streams.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = interruptGrace
	return cmd.Run()
}

func appendValue(args []string, name, value string) []string {
	if value == "" {
		return args
	}
	return append(args, names.FlagValue(name, value))
}

func appendValues(args []string, name string, values []string) []string {
	for _, value := range values {
		args = appendValue(args, name, value)
	}
	return args
}
