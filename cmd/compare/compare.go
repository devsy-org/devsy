package compare

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/secretstore"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

const long = `Run several coding agents on one task and keep the best result (experimental).

Each agent, or each try of one agent, works in its own copy of your repository
in its own workspace. Your working folder and branches are not touched. When
they finish you compare the changes and test results, and keep one as a new
branch.`

const example = `- Three tries of one agent, tested with the project's tests:

    $ devsy agent compare run fix-login --task "Fix the login redirect" \
        --agent claude --tries 3 --pass-env ANTHROPIC_API_KEY --test-cmd "make test"

- Two agents, one of them a command of your own:

    $ devsy agent compare run fix-login --task-file task.md \
        --agent codex --agent mine='./tools/agent.sh "$DEVSY_TASK"'

- Choose a candidate. Copy its full tree ID from JSON status into tree_id.
  Read the diff for that tree before deciding whether to keep it:

    $ devsy agent compare status fix-login --result-format=json
    $ devsy agent compare diff fix-login claude-2 --require-tree "$tree_id"
    $ devsy agent compare keep fix-login claude-2 --require-tree "$tree_id"`

func NewCompareCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	compareCmd := &cobra.Command{
		Use:     "compare",
		Short:   "Run several agents on one task and keep the best result (experimental)",
		Long:    long,
		Example: example,
	}
	compareCmd.AddCommand(
		newRunCmd(globalFlags),
		newStatusCmd(globalFlags),
		newDiffCmd(globalFlags),
		newCheckCmd(globalFlags),
		newMatrixCmd(globalFlags),
		newAnswerCmd(globalFlags),
		newKeepCmd(globalFlags),
		newExportCmd(globalFlags),
		newCancelCmd(globalFlags),
		newRemapProviderCmd(globalFlags),
		newDeleteCmd(globalFlags),
	)
	return compareCmd
}

type session struct {
	flags           *flags.GlobalFlags
	context         string
	defaultProvider string
	store           compare.Store
}

func newSession(globalFlags *flags.GlobalFlags) (*session, error) {
	pm := config.NewReadOnlyPathManager()
	devsyConfig, err := config.LoadConfigWithPathManager(
		pm,
		globalFlags.Context,
		globalFlags.Provider,
	)
	if err != nil {
		return nil, err
	}
	workspaces, err := pm.WorkspacesDir(devsyConfig.DefaultContext)
	if err != nil {
		return nil, err
	}
	root, err := filepath.Abs(filepath.Join(filepath.Dir(workspaces), "comparisons"))
	if err != nil {
		return nil, fmt.Errorf("find the comparison directory: %w", err)
	}
	return &session{
		flags:           globalFlags,
		context:         devsyConfig.DefaultContext,
		defaultProvider: devsyConfig.Current().DefaultProvider,
		store:           compare.Store{Root: root},
	}, nil
}

func (s *session) runner() (*compare.Runner, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the devsy program: %w", err)
	}
	return &compare.Runner{
		Store:  s.store,
		Secret: s.secret,
		Workspaces: func(provider string) batch.Workspaces {
			global := []string{names.FlagValue(names.Context, s.context)}
			if provider = cmp.Or(provider, s.flags.Provider); provider != "" {
				global = append(global, names.FlagValue(names.Provider, provider))
			}
			return batch.CLIWorkspaces{Binary: binary, Global: global}
		},
		Progress: func(candidate compare.Candidate, step string) {
			_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", candidate.ID, step)
		},
	}, nil
}

func (s *session) secret(name string) (string, error) {
	devsyConfig, err := config.LoadConfig(s.flags.Context, s.flags.Provider)
	if err != nil {
		return "", err
	}
	store, err := secrets.NewSecretStoreForConfig(devsyConfig, secretstore.Options())
	if err != nil {
		return "", err
	}
	return store.Get(s.context, name)
}

func (s *session) open(name string) (*compare.Comparison, func(), error) {
	unlock, err := s.store.Lock(name)
	if err != nil {
		return nil, nil, err
	}
	c, err := s.store.Load(name)
	if err == nil && c.PID != 0 {
		c.PID = 0
		err = s.store.Save(c)
	}
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return c, unlock, nil
}

func (s *session) jsonMode() (bool, error) {
	mode, err := output.ResolveMode(s.flags.ResultFormat)
	return mode == output.ModeJSON, err
}

func printJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func (s *session) print(w io.Writer, c *compare.Comparison) error {
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	reviews, _ := s.store.Review(context.Background(), c)
	if isJSON {
		return printJSON(w, struct {
			*compare.Comparison
			Review []compare.Review `json:"review,omitempty"`
		}{c, reviews})
	}
	defer printReview(w, c, reviews)
	rows := make([][]string, 0, len(c.Candidates))
	var hints []string
	for _, candidate := range c.Candidates {
		rows = append(rows, []string{
			candidate.ID, c.ProviderFor(candidate), string(candidate.State), changes(candidate),
			tests(candidate), seconds(candidate.AgentSeconds), batch.Printable(note(c, candidate)),
		})
		if hint := s.hint(c, candidate); hint != "" {
			hints = append(hints, candidate.ID+": "+batch.Printable(hint))
		}
	}
	if c.Warning != "" {
		hints = append(hints, "Note: "+c.Warning)
	}
	_, err = fmt.Fprintln(w, strings.TrimRight(table.Render(
		[]string{
			"Candidate",
			"Provider",
			"State",
			"Changes",
			"Tests",
			"Agent time",
			"Note",
		},
		rows,
	), "\n"))
	for _, line := range hints {
		if err == nil {
			_, err = fmt.Fprintln(w, line)
		}
	}
	return err
}

func changes(candidate *compare.Candidate) string {
	if candidate.Unsaved {
		return "not saved"
	}
	if candidate.Files == 0 {
		return ""
	}
	unit := " files +"
	if candidate.Files == 1 {
		unit = " file +"
	}
	return strconv.Itoa(candidate.Files) + unit + strconv.Itoa(candidate.Insertions) +
		" -" + strconv.Itoa(candidate.Deletions)
}

func tests(candidate *compare.Candidate) string {
	if candidate.Tests == "" {
		return ""
	}
	return candidate.Tests + " in " + seconds(candidate.TestSeconds)
}

func seconds(value float64) string {
	if value == 0 {
		return ""
	}
	return time.Duration(value * float64(time.Second)).Round(100 * time.Millisecond).String()
}

func note(c *compare.Comparison, candidate *compare.Candidate) string {
	var parts []string
	if candidate.Branch != "" {
		parts = append(parts, "kept as branch "+candidate.Branch)
	}
	if candidate.State == compare.StateRunning && candidate.Step != "" {
		parts = append(parts, candidate.Step)
	}
	if candidate.Error != "" {
		first, _, _ := strings.Cut(candidate.Error, "\n")
		parts = append(parts, first)
	}
	if same := c.SameAs(candidate); len(same) > 0 {
		parts = append(parts, "same result as "+strings.Join(same, ", "))
	}
	if candidate.Warning != "" {
		parts = append(parts, candidate.Warning)
	}
	return strings.Join(parts, "; ")
}

func (s *session) stateHints(c *compare.Comparison, candidate *compare.Candidate) []string {
	var parts []string
	switch candidate.State {
	case compare.StateWaiting:
		answer := shellescape.QuoteCommand([]string{
			"devsy",
			"agent",
			"compare",
			"answer",
			c.Name,
			candidate.ID,
			"...",
			"--context",
			s.context,
		})
		parts = append(parts, "last output: "+candidate.LastOutput, "answer with: "+answer)
	case compare.StateUnchanged:
		parts = append(parts, "last output: "+candidate.LastOutput)
	case compare.StateFailed, compare.StateNoLogin, compare.StateCancelled:
		parts = append(parts, "log: "+s.store.LogPath(c.Name, candidate))
	case compare.StateChanged:
		if !candidate.Unsaved && candidate.Tree != "" {
			parts = append(parts, "review with: "+shellescape.QuoteCommand([]string{
				"devsy", "agent", "compare", "diff", c.Name, candidate.ID,
				"--require-tree", candidate.Tree, "--context", s.context,
			}))
		}
	case compare.StatePending, compare.StateRunning:
	}
	return parts
}

func (s *session) hint(c *compare.Comparison, candidate *compare.Candidate) string {
	parts := s.stateHints(c, candidate)
	parts = append(parts, startHint(c, candidate)...)
	parts = append(parts, loginHint(c, candidate)...)
	if candidate.WorkspaceKept {
		parts = append(parts, "workspace "+candidate.Workspace+" is kept")
	}
	return strings.Join(parts, "; ")
}

func startHint(c *compare.Comparison, candidate *compare.Candidate) []string {
	if !strings.HasPrefix(candidate.Error, "start workspace") || len(c.Candidates) < 2 {
		return nil
	}
	return []string{"if the project fixes a port or a container name, run with " +
		names.FlagValue(names.Parallel, "1")}
}

func loginHint(c *compare.Comparison, candidate *compare.Candidate) []string {
	if candidate.State != compare.StateNoLogin {
		return nil
	}
	login := compare.LoginVariables(candidate.Agent)
	if len(login) == 0 {
		return []string{"give it a login with " + names.Flag(names.PassEnv) + ", then run " +
			shellescape.Quote(c.Name) + " again"}
	}
	return []string{"set one of " + strings.Join(login, ", ") + " and add it with " +
		names.Flag(names.PassEnv) + " to a new comparison"}
}

const shownFiles = 4

func printReview(w io.Writer, c *compare.Comparison, reviews []compare.Review) {
	for i, review := range reviews {
		if len(review.Files) == 0 {
			continue
		}
		candidate := c.Candidates[i]
		_, _ = fmt.Fprintf(w, "\n%s (%s)\n", review.ID, verdict(candidate))
		for j, file := range review.Files {
			if j == shownFiles {
				_, _ = fmt.Fprintf(w, "  ... and %d more files\n", len(review.Files)-shownFiles)
				break
			}
			_, _ = fmt.Fprintln(w, "  "+batch.Printable(fileLine(file)))
		}
		if len(review.Watch) > 0 {
			_, _ = fmt.Fprintln(w, "  look at: "+strings.Join(review.Watch, "; "))
		}
	}
}

func verdict(candidate *compare.Candidate) string {
	text := string(candidate.State)
	if candidate.Tests != "" {
		text += ", tests " + candidate.Tests
	}
	return text
}

func fileLine(file compare.FileChange) string {
	line := file.Path + " +" + strconv.Itoa(file.Added) + " -" + strconv.Itoa(file.Removed)
	if file.Binary {
		line = file.Path + " (binary)"
	}
	switch file.Status {
	case "A":
		line += " (new)"
	case "D":
		line += " (deleted)"
	}
	if file.Only {
		line += ", only this candidate"
	}
	return line
}
