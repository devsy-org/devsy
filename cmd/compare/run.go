package compare

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/codingagent"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

const candidateProviderFlag = "candidate-provider"

type runCmd struct {
	global      *flags.GlobalFlags
	options     compare.Options
	agents      []string
	placements  []string
	taskFile    string
	source      string
	waitingExit int
	loginExit   int
	retryFailed bool
	dryRun      bool
}

func newRunCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &runCmd{global: globalFlags}
	cobraCommand := &cobra.Command{
		Use:   "run <name>",
		Short: "Start a comparison, or resume one",
		Long: `Start a comparison, or resume one.

To start, give the task and at least one agent. An agent is a built-in name
(` + strings.Join(codingagent.Names(), ", ") + `) or name=command. The command
runs inside each copy with DEVSY_TASK, DEVSY_CANDIDATE and DEVSY_TRY set and no
input. The built-in command lines are not yet tested against the real agents.

Use --candidate-provider candidate=provider for a specific candidate. With
multiple tries, include the try number in the candidate ID, as in claude-2.

Use --dry-run to validate and preview a new comparison without starting it.

To resume after an interrupt or a crash, give only the name: candidates that did
not finish run again, and finished ones are left alone.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(c, args[0])
		},
	}
	cmd.registerTaskFlags(cobraCommand)
	cmd.registerWorkspaceFlags(cobraCommand)
	cliflags.Add(cobraCommand, cliflags.Bool(&cmd.dryRun, names.DryRun, false,
		"Validate and show what would run without starting a comparison"))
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
		cliflags.StringArray(&cmd.placements, candidateProviderFlag, nil,
			"Provider for one candidate, as candidate=provider (repeatable)"),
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
	names.Parallel: true, names.Timeout: true, names.RetryFailed: true, names.DryRun: true,
}

func (cmd *runCmd) run(c *cobra.Command, name string) error {
	s, err := newSession(cmd.global)
	if err != nil {
		return err
	}
	if cmd.dryRun {
		return cmd.plan(c, s, name)
	}
	if _, err := s.jsonMode(); err != nil {
		return err
	}
	ctx, cancel := up.WithSignals(c.Context())
	defer cancel()
	c.SetContext(ctx)
	return cmd.runInSession(c, s, name)
}

func (cmd *runCmd) runInSession(c *cobra.Command, s *session, name string) error {
	var prepared *compare.Comparison
	if len(cmd.placements) > 0 {
		var err error
		prepared, err = cmd.load(c, s, name, nil)
		if err != nil {
			return err
		}
	}
	unlock, err := s.store.Lock(name)
	if err != nil {
		return err
	}
	defer unlock()

	comparison, err := cmd.load(c, s, name, prepared)
	if err != nil {
		return err
	}
	runner, err := s.runner()
	if err != nil {
		return err
	}
	runner.RetryFailed = cmd.retryFailed
	return report(s, comparison, runner.Run(c.Context(), comparison))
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
	c *cobra.Command, s *session, name string, prepared *compare.Comparison,
) (*compare.Comparison, error) {
	existing, err := s.store.Load(name)
	if errors.Is(err, compare.ErrNotFound) {
		if prepared != nil {
			return prepared, nil
		}
		return cmd.create(c.Context(), s, name)
	}
	if err != nil {
		return nil, err
	}
	return cmd.resume(c, existing, name)
}

func (cmd *runCmd) resume(
	c *cobra.Command, existing *compare.Comparison, name string,
) (*compare.Comparison, error) {
	if cmd.dryRun {
		return nil, fmt.Errorf("comparison %s already exists: --dry-run requires a new name", name)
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
	if cmd.global.Provider != "" && slices.ContainsFunc(existing.Candidates,
		func(c *compare.Candidate) bool { return c.Provider == "" }) {
		existing.Options.Provider = cmd.global.Provider
	}
	if c.Flags().Changed(names.Parallel) {
		existing.Options.Parallel = min(max(cmd.options.Parallel, 1), compare.MaxParallel)
	}
	if c.Flags().Changed(names.Timeout) {
		existing.Options.Timeout = max(cmd.options.Timeout, time.Second)
	}
}

func (cmd *runCmd) create(
	ctx context.Context,
	s *session,
	name string,
) (*compare.Comparison, error) {
	options := cmd.options
	var err error
	if options.Task, err = cmd.task(); err != nil {
		return nil, err
	}
	if options.Agents, err = cmd.parseAgents(); err != nil {
		return nil, err
	}
	comparison, err := compare.New(name, options)
	if err != nil {
		return nil, err
	}
	if err := cmd.applyPlacements(comparison); err != nil {
		return nil, err
	}
	if err := s.resolvePlacements(comparison); err != nil {
		return nil, err
	}
	comparison.Options.Source, err = compare.ResolveSource(ctx, cmd.source)
	if err != nil {
		return nil, err
	}
	return comparison, nil
}

func (cmd *runCmd) applyPlacements(comparison *compare.Comparison) error {
	for _, value := range cmd.placements {
		id, name, _ := strings.Cut(value, "=")
		if id == "" || !validProviderName(name) {
			return fmt.Errorf("invalid %s %q: expected candidate=provider",
				names.Flag(candidateProviderFlag), value)
		}
		candidate, err := comparison.Candidate(id)
		if err != nil {
			return fmt.Errorf("%s: %w", names.Flag(candidateProviderFlag), err)
		}
		if candidate.Provider != "" {
			return fmt.Errorf("%s: candidate %q has more than one provider mapping",
				names.Flag(candidateProviderFlag), id)
		}
		candidate.Provider = name
	}
	return nil
}

func validProviderName(name string) bool {
	return name != "" && len(name) <= 32 && !provider.ProviderNameRegEx.MatchString(name)
}

func (s *session) resolvePlacements(comparison *compare.Comparison) error {
	pm := config.NewReadOnlyPathManager()
	comparison.Options.Provider = s.defaultProvider
	checked := make(map[string]bool)
	for _, candidate := range comparison.Candidates {
		if candidate.Provider == "" {
			candidate.Provider = s.defaultProvider
		}
		if candidate.Provider == "" || checked[candidate.Provider] {
			continue
		}
		if !validProviderName(candidate.Provider) {
			return fmt.Errorf("candidate %q: invalid provider name", candidate.ID)
		}
		checked[candidate.Provider] = true
		_, err := provider.LoadProviderConfigWithPathManager(pm, s.context, candidate.Provider)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("candidate %q: provider %q is not installed in context %q",
				candidate.ID, candidate.Provider, s.context)
		}
		if err != nil {
			return fmt.Errorf(
				"candidate %q: load provider %q: %w",
				candidate.ID,
				candidate.Provider,
				err,
			)
		}
	}
	return nil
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
		if missing := compare.MissingLogin(
			agent,
			cmd.options.PassEnv,
		); !cmd.dryRun &&
			len(missing) > 0 {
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
