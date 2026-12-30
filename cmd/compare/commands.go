package compare

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/spf13/cobra"
	flag "github.com/spf13/pflag"
)

type pflagFlag = flag.Flag

func newStatusCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:     "status [name]",
		Aliases: []string{"list", "ls"},
		Short:   "Show all comparisons, or one with its candidates side by side",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return s.list()
			}
			c, err := s.store.Load(args[0])
			if err != nil {
				return err
			}
			return s.print(os.Stdout, c)
		},
	}
}

func (s *session) list() error {
	all, err := s.store.List()
	if err != nil {
		return err
	}
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		if all == nil {
			all = []*compare.Comparison{}
		}
		return printJSON(os.Stdout, all)
	}
	if len(all) == 0 {
		_, err = fmt.Fprintln(os.Stdout,
			"No comparisons. Start one with: devsy agent compare run --help")
		return err
	}
	rows := make([][]string, 0, len(all))
	for _, c := range all {
		rows = append(rows, []string{
			c.Name, strconv.Itoa(len(c.Candidates)), strconv.Itoa(c.Unfinished()),
			c.Options.Source, c.Created.Local().Format(time.DateTime),
		})
	}
	_, err = fmt.Fprintln(os.Stdout, strings.TrimRight(table.Render(
		[]string{"Name", "Candidates", "Not finished", "Repository", "Created"}, rows), "\n"))
	return err
}

const requireTreeFlag = "require-tree"

func requireTree(cmd *cobra.Command, candidate *compare.Candidate) error {
	if !cmd.Flags().Changed(requireTreeFlag) {
		return nil
	}
	tree, err := cmd.Flags().GetString(requireTreeFlag)
	if err != nil {
		return err
	}
	return requireCandidateTree(candidate, tree)
}

func requireCandidateTree(candidate *compare.Candidate, tree string) error {
	if (len(tree) != 40 && len(tree) != 64) || !batch.IsObject(tree) {
		return errors.New("--require-tree needs a full Git tree ID from comparison status")
	}
	if candidate.Unsaved || candidate.Tree != tree {
		return fmt.Errorf(
			"candidate %s no longer matches the requested tree; review it again",
			candidate.ID,
		)
	}
	return nil
}

func newDiffCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diff <name> <candidate> [other-candidate]",
		Short: "Show one candidate's change, or the difference between two candidates",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			comparison, err := s.store.Load(args[0])
			if err != nil {
				return err
			}
			candidate, err := comparison.Candidate(args[1])
			if err != nil {
				return err
			}
			if err := requireTree(c, candidate); err != nil {
				return err
			}
			var other *compare.Candidate
			if len(args) == 3 {
				if other, err = comparison.Candidate(args[2]); err != nil {
					return err
				}
			}
			diff, err := s.store.Diff(c.Context(), comparison, candidate, other)
			if err != nil {
				return err
			}
			if diff == "" {
				_, err = fmt.Fprintln(os.Stderr, "No difference.")
				return err
			}
			_, err = fmt.Fprintln(os.Stdout, batch.Printable(diff))
			return err
		},
	}
	cmd.Flags().
		String(requireTreeFlag, "", "Require the first candidate to have this saved Git tree ID")
	return cmd
}

func newAnswerCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "answer <name> <candidate> <text>",
		Short: "Continue a candidate that stopped to ask for input",
		Long: `Continue a candidate that stopped to ask for input.

The agent's command runs again in the same copy, with the answer on its input
and in DEVSY_ANSWER.`,
		Args: cobra.ExactArgs(3),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			comparison, unlock, err := s.open(args[0])
			if err != nil {
				return err
			}
			defer unlock()
			candidate, err := comparison.Candidate(args[1])
			if err != nil {
				return err
			}
			runner, err := s.runner()
			if err != nil {
				return err
			}
			ctx, cancel := up.WithSignals(c.Context())
			defer cancel()
			runErr := runner.Answer(ctx, comparison, candidate, args[2])
			if err := errors.Join(runErr, s.print(os.Stdout, comparison)); err != nil {
				return err
			}
			return answerResult(candidate)
		},
	}
}

func answerResult(candidate *compare.Candidate) error {
	switch candidate.State {
	case compare.StateChanged, compare.StateUnchanged, compare.StateWaiting:
		return nil
	default:
		return fmt.Errorf("candidate %s did not finish: %s", candidate.ID, candidate.Error)
	}
}

func newKeepCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	request := compare.KeepRequest{}
	cmd := &cobra.Command{
		Use:   "keep <name> <candidate>",
		Short: "Bring one candidate's change into your repository as a new branch",
		Long: `Bring one candidate's change into your repository as a new branch.

The change becomes one commit on the commit the agents started from. Nothing is
checked out or merged: your working folder, index and current branch stay as
they are.`,
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			comparison, unlock, err := s.open(args[0])
			if err != nil {
				return err
			}
			defer unlock()
			candidate, err := comparison.Candidate(args[1])
			if err != nil {
				return err
			}
			if err := requireTree(c, candidate); err != nil {
				return err
			}
			if err := s.store.Keep(c.Context(), comparison, candidate, request); err != nil {
				return err
			}
			if comparison.Base != comparison.Head {
				_, _ = fmt.Fprintln(os.Stdout, "The branch starts from a commit that holds your "+
					"uncommitted work from when the comparison began. If that work has changed "+
					"since, cherry-pick the branch's last commit instead of merging.")
			}
			_, err = fmt.Fprintf(os.Stdout,
				"Created branch %s in %s. Your working folder is unchanged.\n"+
					"Look at it with 'git diff HEAD...%s' and merge it with 'git merge %s'.\n",
				candidate.Branch, comparison.Options.Source, candidate.Branch, candidate.Branch)
			if err == nil && comparison.Base != comparison.Head {
				_, err = fmt.Fprintln(os.Stdout,
					"The branch also holds the uncommitted work the agents started from. "+
						"Commit or stash that work before you merge.")
			}
			return err
		},
	}
	cmd.Flags().
		String(requireTreeFlag, "", "Keep only if the candidate still has this saved Git tree ID")
	cliflags.Add(cmd,
		cliflags.String(&request.Branch, names.Branch, "",
			"Name of the new branch (default compare/<name>-<candidate>)"),
		cliflags.String(&request.Message, names.Message, "", "Commit message (default: the task)"),
	)
	return cmd
}

func newCancelCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "stop <name>",
		Short: "Stop a running comparison from another terminal",
		Long: `Stop a running comparison from another terminal.

The run saves what each agent changed so far, removes the copies and ends.
Resume it later with 'devsy agent compare run <name>'.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			unlock, err := s.store.Lock(args[0])
			if err == nil {
				unlock()
				_, err = fmt.Fprintln(os.Stderr, "No run of "+args[0]+" is in progress.")
				return err
			}
			if !errors.Is(err, compare.ErrInUse) {
				return err
			}
			comparison, err := s.store.Load(args[0])
			if err != nil {
				return err
			}
			if comparison.PID == 0 {
				return fmt.Errorf("%s is in use, but not by a run that can be cancelled", args[0])
			}
			process, err := os.FindProcess(comparison.PID)
			if err == nil {
				err = process.Signal(os.Interrupt)
			}
			if err != nil {
				return fmt.Errorf("signal the run (process %d): %w", comparison.PID, err)
			}
			_, err = fmt.Fprintln(os.Stderr,
				"Asked the run to stop. It saves changes made so far first.")
			return err
		},
	}
}

func newDeleteCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	force := false
	cmd := &cobra.Command{
		Use:     "delete <name>",
		Aliases: []string{"rm"},
		Short:   "Remove a comparison's copies, workspaces and saved changes",
		Long: `Remove a comparison's copies, workspaces and saved changes.

Only the workspaces and folders this comparison made are removed. Branches made
by 'devsy agent compare keep' stay in your repository.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			comparison, unlock, err := s.open(args[0])
			if err != nil {
				return err
			}
			defer unlock()
			if unkept := comparison.Unkept(); unkept > 0 && !force {
				return fmt.Errorf("%d candidates have changes and none was kept: review them with "+
					"devsy agent compare status %s, or pass %s to discard them",
					unkept, shellescape.Quote(args[0]), names.Flag(names.Force))
			}
			runner, err := s.runner()
			if err != nil {
				return err
			}
			var output bytes.Buffer
			if err := runner.Delete(c.Context(), comparison, &output); err != nil {
				_, _ = os.Stderr.Write(output.Bytes())
				return err
			}
			return nil
		},
	}
	cliflags.Add(cmd, cliflags.Bool(&force, names.Force, false,
		"Discard candidates' changes even if none was kept"))
	return cmd
}
