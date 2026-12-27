package compare

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

type runCmd struct {
	global      *flags.GlobalFlags
	options     compare.Options
	agents      []string
	taskFile    string
	source      string
	waitingExit int
	loginExit   int
	retryFailed bool
}

func newRunCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &runCmd{global: globalFlags}
	cobraCommand := &cobra.Command{
		Use:   "run <name>",
		Short: "Start a comparison, or resume one",
		Long: `Start a comparison, or resume one.

To start, give the task and at least one agent. An agent is a built-in name
(` + strings.Join(compare.PresetNames(), ", ") + `) or name=command. The command
runs inside each copy with DEVSY_TASK, DEVSY_CANDIDATE and DEVSY_TRY set and no
input. The built-in command lines are not yet tested against the real agents.

To resume after an interrupt or a crash, give only the name: candidates that did
not finish run again, and finished ones are left alone.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(c, args[0])
		},
	}
	cmd.registerTaskFlags(cobraCommand)
	cmd.registerWorkspaceFlags(cobraCommand)
	return cobraCommand
}

func (cmd *runCmd) registerTaskFlags(c *cobra.Command) {
	cliflags.Add(c,
		cliflags.String(&cmd.options.Task, names.Task, "", "The task every agent receives"),
		cliflags.String(&cmd.taskFile, names.TaskFile, "", "File holding the task"),
		cliflags.StringArray(&cmd.agents, names.Agent, nil,
			"Agent to run, as a built-in name or name=command (repeatable)"),
		cliflags.Int(&cmd.options.Tries, names.Tries, 1, "Tries of each agent (1-8)"),
		cliflags.String(&cmd.source, names.Source, ".", "Local git repository to work on"),
		cliflags.Bool(&cmd.options.IncludeUncommitted, names.IncludeUncommitted, false,
			"Start the agents from your working folder as it is, not from the last commit"),
		cliflags.String(
			&cmd.options.SetupCommand,
			names.SetupCmd,
			"",
			"Shell command run in each copy before the agent; its files are not part of the change",
		),
		cliflags.String(&cmd.options.TestCommand, names.TestCmd, "",
			"Shell command that tests each candidate's change"),
		cliflags.Int(&cmd.waitingExit, names.WaitingExit, 0,
			"Exit status with which a name=command agent says it needs input"),
		cliflags.Int(&cmd.loginExit, names.LoginExit, 0,
			"Exit status with which a name=command agent says it is not signed in"),
		cliflags.Int(&cmd.options.Parallel, names.Parallel, compare.DefaultParallel,
			"Candidates to run at once (1-16)"),
		cliflags.Duration(&cmd.options.Timeout, names.Timeout, compare.DefaultTimeout,
			"Time limit for each candidate"),
		cliflags.Bool(&cmd.retryFailed, names.RetryFailed, false,
			"When resuming, also run failed candidates again; their saved changes are replaced"),
	)
}

func (cmd *runCmd) registerWorkspaceFlags(c *cobra.Command) {
	cliflags.Add(c,
		cliflags.Bool(&cmd.options.KeepWorkspaces, names.KeepWorkspaces, false,
			"Keep every candidate's workspace after its change is saved"),
		cliflags.Bool(&cmd.options.Trusted, names.TrustRepository, false,
			"Let the repository use this machine: host commands, mounts and your credentials"),
		cliflags.StringArray(&cmd.options.PassEnv, names.PassEnv, nil,
			"Host environment variable the agents and tests receive; its value is not saved"),
		cliflags.StringArray(&cmd.options.Secrets, names.Secret, nil,
			"Secret for the workspace (see 'devsy workspace up'); "+
				"a stored secret is also given to the agent and tests"),
		cliflags.StringArray(&cmd.options.Env, names.Env, nil,
			"Stored Devsy env var to inject as NAME[=TARGET]"),
		cliflags.String(&cmd.options.Devcontainer, names.DevContainer, "",
			"Devcontainer config source, as for 'devsy workspace up'"),
		cliflags.String(&cmd.options.MachineProfile, names.MachineProfile, "",
			"Machine profile for each workspace"),
		cliflags.String(&cmd.options.PrebuildRepo, names.PrebuildRepo, "",
			"Registry repository with prebuilt images, as for 'devsy workspace up'"),
		cliflags.StringArray(&cmd.options.ProviderOptions, names.ProviderOption, nil,
			"Provider option in the form KEY=VALUE"),
	)
}

var resumeFlags = map[string]bool{
	names.Parallel: true, names.Timeout: true, names.RetryFailed: true,
}

func (cmd *runCmd) run(c *cobra.Command, name string) error {
	s, err := newSession(cmd.global)
	if err != nil {
		return err
	}
	if _, err := s.jsonMode(); err != nil {
		return err
	}
	unlock, err := s.store.Lock(name)
	if err != nil {
		return err
	}
	defer unlock()

	ctx, cancel := up.WithSignals(c.Context())
	defer cancel()
	comparison, err := cmd.load(ctx, c, s, name)
	if err != nil {
		return err
	}
	runner, err := s.runner()
	if err != nil {
		return err
	}
	runner.RetryFailed = cmd.retryFailed
	return report(s, comparison, runner.Run(ctx, comparison))
}

func report(s *session, comparison *compare.Comparison, runErr error) error {
	if err := s.print(os.Stdout, comparison); err != nil {
		return errors.Join(runErr, err)
	}
	if runErr != nil {
		return runErr
	}
	if unfinished := comparison.Unfinished(); unfinished > 0 {
		return fmt.Errorf("%d of %d candidates did not finish",
			unfinished, len(comparison.Candidates))
	}
	return nil
}

func (cmd *runCmd) load(
	ctx context.Context, c *cobra.Command, s *session, name string,
) (*compare.Comparison, error) {
	existing, err := s.store.Load(name)
	switch {
	case errors.Is(err, compare.ErrNotFound):
		return cmd.create(ctx, name)
	case err != nil:
		return nil, err
	}
	var changed []string
	c.Flags().Visit(func(flag *pflagFlag) {
		if !resumeFlags[flag.Name] && c.LocalFlags().Lookup(flag.Name) != nil {
			changed = append(changed, names.Flag(flag.Name))
		}
	})
	if len(changed) > 0 {
		return nil, fmt.Errorf("comparison %s already exists: resume it without %v, "+
			"or delete it with 'devsy agent compare delete %s'", name, changed, name)
	}
	cmd.override(c, existing)
	return existing, nil
}

func (cmd *runCmd) override(c *cobra.Command, existing *compare.Comparison) {
	if cmd.global.Provider != "" {
		existing.Options.Provider = cmd.global.Provider
	}
	if c.Flags().Changed(names.Parallel) {
		existing.Options.Parallel = min(max(cmd.options.Parallel, 1), compare.MaxParallel)
	}
	if c.Flags().Changed(names.Timeout) {
		existing.Options.Timeout = max(cmd.options.Timeout, time.Second)
	}
}

func (cmd *runCmd) create(ctx context.Context, name string) (*compare.Comparison, error) {
	options := cmd.options
	options.Provider = cmd.global.Provider
	var err error
	if options.Task, err = cmd.task(); err != nil {
		return nil, err
	}
	if options.Agents, err = cmd.parseAgents(); err != nil {
		return nil, err
	}
	if options.Source, err = compare.ResolveSource(ctx, cmd.source); err != nil {
		return nil, err
	}
	return compare.New(name, options)
}

func (cmd *runCmd) task() (string, error) {
	if cmd.taskFile == "" {
		return cmd.options.Task, nil
	}
	if cmd.options.Task != "" {
		return "", fmt.Errorf("give %s or %s, not both",
			names.Flag(names.Task), names.Flag(names.TaskFile))
	}
	data, err := os.ReadFile(cmd.taskFile)
	if err != nil {
		return "", fmt.Errorf("read the task: %w", err)
	}
	return string(data), nil
}

func (cmd *runCmd) parseAgents() ([]compare.Agent, error) {
	agents := make([]compare.Agent, 0, len(cmd.agents))
	for _, value := range cmd.agents {
		agent, err := compare.ParseAgent(value)
		if err != nil {
			return nil, err
		}
		if strings.Contains(value, "=") {
			agent.WaitingExit, agent.LoginExit = cmd.waitingExit, cmd.loginExit
		}
		if missing := compare.MissingLogin(agent, cmd.options.PassEnv); len(missing) > 0 {
			_, _ = fmt.Fprintf(
				os.Stderr,
				"Note: %s usually needs a login. Pass one of %s with %s if the workspace has none.\n",
				agent.Name,
				strings.Join(missing, ", "),
				names.Flag(names.PassEnv),
			)
		}
		agents = append(agents, agent)
	}
	return agents, nil
}
