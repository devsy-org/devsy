package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	workspacepkg "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type ForkResult struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Folder   string `json:"folder"`
	Commit   string `json:"commit"`
}

type forkRequest struct {
	global *flags.GlobalFlags
	result ForkResult
}

func newForkCmd(global *flags.GlobalFlags) *cobra.Command {
	request := forkRequest{global: global}
	cmd := &cobra.Command{
		Use: "fork <running-workspace> --id <new-id> --to <provider> " +
			"--workspace-folder <new-folder> --require-commit <sha>",
		Short: "Start a separate workspace from a running workspace's committed Git HEAD",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return request.run(cmd, args[0])
		},
	}
	cliflags.Add(
		cmd,
		cliflags.String(&request.result.ID, names.ID, "", "Unused workspace ID"),
		cliflags.String(&request.result.Provider, "to", "", "Provider for the new workspace"),
		cliflags.String(
			&request.result.Folder,
			names.WorkspaceFolder,
			"",
			"New local checkout folder to retain",
		),
		cliflags.String(
			&request.result.Commit,
			"require-commit",
			"",
			"Full checked-out Git commit ID from the source",
		),
	)
	return cmd
}

func (r *forkRequest) run(cmd *cobra.Command, source string) error {
	mode, err := output.ResolveMode(r.global.ResultFormat)
	if err != nil {
		return err
	}
	if err := r.validate(source); err != nil {
		return err
	}
	ctx, stop := up.WithSignals(cmd.Context())
	defer stop()
	cfg, err := config.LoadConfig(r.global.Context, r.result.Provider)
	if err != nil {
		return err
	}
	if err := r.start(ctx, cfg, source, cmd); err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(r.result)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Started %s on %s from %s in %s\n",
		r.result.ID, r.result.Provider, r.result.Commit, r.result.Folder)
	return err
}

func (r *forkRequest) validate(source string) error {
	if source == "" || r.result.ID == "" || r.result.Folder == "" || r.result.ID == source {
		return errors.New(
			"supply a source workspace, a different --id and a new --workspace-folder",
		)
	}
	if err := workspacepkg.ValidateID(source); err != nil {
		return err
	}
	if err := workspacepkg.ValidateID(r.result.ID); err != nil {
		return err
	}
	if !validForkProvider(r.result.Provider) {
		return errors.New("supply a valid target provider with --to")
	}
	folder, err := filepath.Abs(r.result.Folder)
	r.result.Folder = folder
	return err
}

func validForkProvider(name string) bool {
	return name != "" && len(name) <= 32 && !provider.ProviderNameRegEx.MatchString(name)
}

func (r *forkRequest) start(
	ctx context.Context,
	cfg *config.Config,
	source string,
	cmd *cobra.Command,
) error {
	exists, err := workspacepkg.CheckExists(ctx, cfg, workspacepkg.LookupOptions{ID: r.result.ID})
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("workspace %q already exists", r.result.ID)
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	cli := batch.CLIWorkspaces{
		Binary: binary,
		Global: r.arguments(cfg.DefaultContext, r.global.Provider),
	}
	if r.global.Owner != "" {
		cli.Global = append(cli.Global, names.FlagValue(names.Owner, r.global.Owner.String()))
	}
	access := goal.WorkspaceAccess{Exec: cli.Exec}
	if err := access.Fork(ctx, source, r.result.Folder, r.result.Commit); err != nil {
		return err
	}
	cli.Global = r.arguments(cfg.DefaultContext, r.result.Provider)
	req := batch.UpRequest{
		ID:    r.result.ID,
		Dir:   r.result.Folder,
		Log:   cmd.ErrOrStderr(),
		Extra: []string{"--create-only"},
	}
	if err := cli.Up(ctx, req); err != nil {
		return fmt.Errorf("fork startup failed; checkout retained at %s: %w", r.result.Folder, err)
	}
	return nil
}

func (r *forkRequest) arguments(contextName, placement string) []string {
	args := []string{
		names.FlagValue(names.Context, contextName),
		names.Flag(names.NoHostCredentials),
		names.Flag(names.NoStatus),
	}
	if r.global.DevsyHome != "" {
		args = append(args, names.FlagValue(names.Home, r.global.DevsyHome))
	}
	if placement != "" {
		args = append(args, names.FlagValue(names.Provider, placement))
	}
	return args
}
