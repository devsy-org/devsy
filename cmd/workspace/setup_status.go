package workspace

import (
	"context"
	"errors"
	"fmt"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

const setupRunFlag = "--" + flagRun

func newSetupStatusCmd(global *flags.GlobalFlags) *cobra.Command {
	logs := &LogsCmd{GlobalFlags: global}
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "setup-status <workspace> --run <run-id>",
		Short: "Check the outcome of a workspace up run, including deferred hooks",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout < 0 || logs.RunID == "" || logs.RunID == runLatest {
				return errors.New("supply an exact --run ID and a nonnegative --timeout")
			}
			return logs.showSetupStatus(cmd, args, timeout)
		},
	}
	cliflags.Add(
		cmd,
		cliflags.String(&logs.RunID, flagRun, "", "Exact runId returned by workspace up"),
		cliflags.Duration(
			&timeout,
			names.Timeout,
			0,
			"Wait up to this long for completion (0 checks once)",
		),
	)
	_ = cmd.MarkFlagRequired(flagRun)
	return cmd
}

func (cmd *LogsCmd) showSetupStatus(c *cobra.Command, args []string, timeout time.Duration) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	gate := cliflags.SetupGate{Run: cmd.RunID, Timeout: timeout}
	v, err := SetupStatus(c.Context(), cmd.GlobalFlags, args[0], gate)
	if err != nil {
		return err
	}
	return printSetupVerdict(c, mode, setupTarget{workspaceID: args[0], context: cmd.Context}, v)
}

func SetupStatus(
	ctx context.Context, global *flags.GlobalFlags, workspace string, gate cliflags.SetupGate,
) (*workspacelogs.SetupVerdict, error) {
	cmd := LogsCmd{GlobalFlags: global, RunID: gate.Run}
	cfg, err := config.LoadConfigWithPathManager(
		config.NewReadOnlyPathManager(), cmd.Context, cmd.Provider,
	)
	if err != nil {
		return nil, err
	}
	target, err := cmd.resolveTarget(cfg, []string{workspace})
	if err != nil {
		return nil, err
	}
	if target.uid == "" {
		return nil, errors.New("setup status requires a saved workspace")
	}
	return target.verdict(ctx, gate.Run, gate.Timeout)
}

func (t setupTarget) verdict(
	ctx context.Context, run string, timeout time.Duration,
) (*workspacelogs.SetupVerdict, error) {
	store, err := workspacelogs.OpenDefault()
	if err != nil {
		return nil, err
	}
	r := &setupReader{store: store, refresher: newRefresher(t), flags: setupLogsFlags{RunID: run}}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return r.setupStatus(ctx, t, timeout)
}

func (t setupTarget) inspectRun(runID string) string {
	args := []string{
		config.BinaryName,
		cmdWorkspace,
		cmdLogs,
		t.workspaceID,
		names.Flag(names.Source),
		sourceSetup,
		setupRunFlag,
		runID,
	}
	if t.context != "" {
		args = append(args, names.Flag(names.Context), t.context)
	}
	return shellescape.QuoteCommand(args)
}

func printSetupVerdict(
	c *cobra.Command,
	mode string,
	target setupTarget,
	v *workspacelogs.SetupVerdict,
) error {
	var err error
	if mode == output.ModeJSON {
		err = writeJSONLine(c.OutOrStdout(), v)
	} else {
		verdict := "Incomplete"
		if v.Passed {
			verdict = "Passed"
		} else if len(v.Failed) > 0 || v.CommandState == workspacelogs.CommandFailed ||
			v.CommandState == workspacelogs.CommandCanceled {
			verdict = "Failed"
		}
		logs := target.inspectRun(v.RunID)
		_, err = fmt.Fprintf(
			c.OutOrStdout(),
			"%s: run %s; command=%s capture=%s complete=%t failed=%d unresolved=%d\nInspect setup output: %s\n",
			verdict,
			v.RunID,
			v.CommandState,
			v.CaptureState,
			v.Complete,
			len(v.Failed),
			len(v.Unresolved),
			logs,
		)
	}
	if err == nil && !v.Passed {
		return &clierr.CommandExitError{Code: exitcode.Failure}
	}
	return err
}

func (r *setupReader) setupStatus(
	ctx context.Context,
	t setupTarget,
	timeout time.Duration,
) (*workspacelogs.SetupVerdict, error) {
	var last time.Time
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m, err := r.upManifest(t)
		if err != nil {
			return nil, err
		}
		if m.Complete() || !m.Active() && !last.IsZero() {
			return r.store.Verdict(ctx, m.RunID)
		}
		r.pollRefresh(ctx, m.RunID, &last)
		if timeout == 0 {
			return r.store.Verdict(ctx, m.RunID)
		}
	}
}

func (r *setupReader) upManifest(t setupTarget) (*workspacelogs.RunManifest, error) {
	m, err := r.store.Manifest(r.flags.RunID)
	if err != nil {
		return nil, runLookupError(err, r.flags.RunID)
	}
	if err := checkRunBelongsTo(m, t); err != nil {
		return nil, err
	}
	if m.Command != "up" || m.WorkspaceUID == nil || *m.WorkspaceUID != t.uid {
		return nil, errors.New("expected an up run bound to the selected workspace identity")
	}
	return m, nil
}
