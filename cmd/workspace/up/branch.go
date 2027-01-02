package up

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/internal/branchworktree"
	"github.com/devsy-org/devsy/internal/file"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/trust"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

const maxBranchWorkspaceID = 48

var notInWorkspaceID = regexp.MustCompile(`[^a-z0-9]+`)

func (cmd *UpCmd) prepareBranch(
	ctx context.Context,
	devsyConfig *config.Config,
	args []string,
) ([]string, error) {
	if cmd.Branch == "" {
		return args, nil
	}
	folder, err := cmd.branchFolder(args)
	if err != nil {
		return nil, err
	}
	if err := cmd.checkBranchProvider(devsyConfig); err != nil {
		return nil, err
	}
	worktree, err := branchworktree.Ensure(ctx, folder, cmd.Branch)
	if err != nil {
		return nil, fmt.Errorf("prepare worktree for %s: %w", cmd.Branch, err)
	}
	if err := inheritTrust(worktree); err != nil {
		return nil, err
	}
	if err := cmd.nameBranchWorkspace(ctx, devsyConfig, worktree); err != nil {
		return nil, err
	}
	if worktree.Created {
		log.Infof("created worktree %s for branch %s", worktree.Path, worktree.Branch)
	}
	cmd.worktree = &provider2.WorkspaceWorktree{
		Repository: worktree.Repository,
		Path:       worktree.Path,
		Branch:     worktree.Branch,
		Base:       worktree.Base,
	}
	return []string{worktree.Path}, nil
}

func (cmd *UpCmd) branchFolder(args []string) (string, error) {
	switch {
	case cmd.Source != "" || cmd.FromSnapshot != "" || cmd.createOnly:
		return "", fmt.Errorf("%s needs a repository folder and cannot be combined with "+
			"another source", names.Flag(names.Branch))
	case cmd.RestrictHostAccess:
		return "", errors.New("a restricted workspace cannot use a worktree")
	case len(args) > 1:
		return "", fmt.Errorf("%s takes one repository folder", names.Flag(names.Branch))
	}
	folder := "."
	if len(args) == 1 {
		folder = args[0]
	}
	if isDir, _ := file.IsLocalDir(folder); !isDir {
		return "", fmt.Errorf("%s needs a repository folder on this computer, not %q",
			names.Flag(names.Branch), folder)
	}
	return filepath.Abs(folder)
}

func (cmd *UpCmd) checkBranchProvider(devsyConfig *config.Config) error {
	if runtime.GOOS == "windows" {
		return fmt.Errorf("%s is not supported on Windows yet", names.Flag(names.Branch))
	}
	name := cmd.Provider
	if name == "" {
		name = devsyConfig.Current().DefaultProvider
	}
	if name == "" {
		return nil
	}
	found, err := workspace.FindProvider(devsyConfig, name)
	if err != nil {
		return err
	}
	local, _ := found.Config.Agent.Local.Bool()
	if !local || !found.Config.Agent.IsDockerDriver() {
		return fmt.Errorf("%s needs Docker or Podman on this computer, not provider %s",
			names.Flag(names.Branch), name)
	}
	return nil
}

func inheritTrust(worktree *branchworktree.Worktree) error {
	if !worktree.Created {
		return nil
	}
	store, err := trust.Open()
	if err != nil {
		return err
	}
	trusted, err := store.Contains(trust.KeyFor(worktree.Repository))
	if err != nil || !trusted {
		return err
	}
	return store.Add(trust.KeyFor(worktree.Path))
}

func (cmd *UpCmd) nameBranchWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	worktree *branchworktree.Worktree,
) error {
	all, err := workspace.List(ctx, devsyConfig, true, cmd.Owner)
	if err != nil {
		return err
	}
	if cmd.ID == "" {
		cmd.ID = branchWorkspaceID(worktree.Repository, worktree.Branch)
		for _, entry := range all {
			if branchworktree.SameFolder(entry.Source.LocalFolder, worktree.Path) {
				cmd.ID = entry.ID
				return nil
			}
		}
	}
	for _, entry := range all {
		if entry.ID == cmd.ID &&
			!branchworktree.SameFolder(entry.Source.LocalFolder, worktree.Path) {
			return takenWorkspaceError(cmd.ID)
		}
	}
	return nil
}

func takenWorkspaceError(id string) error {
	return fmt.Errorf("workspace %s already exists for something else; choose a name with %s",
		id, names.Flag(names.ID))
}

func (cmd *UpCmd) checkBranchWorkspace(client client2.BaseWorkspaceClient) error {
	if cmd.worktree == nil {
		return nil
	}
	found := client.WorkspaceConfig()
	if !branchworktree.SameFolder(found.Source.LocalFolder, cmd.worktree.Path) {
		return takenWorkspaceError(found.ID)
	}
	return nil
}

func branchWorkspaceID(repository, branch string) string {
	id := strings.ToLower(filepath.Base(repository) + "-" + branch)
	id = strings.Trim(notInWorkspaceID.ReplaceAllString(id, "-"), "-")
	if len(id) > maxBranchWorkspaceID {
		id = strings.TrimRight(id[:maxBranchWorkspaceID], "-")
	}
	return id
}

func (cmd *UpCmd) cleanMergedBranches(
	ctx context.Context,
	devsyConfig *config.Config,
	current string,
) {
	if cmd.worktree == nil {
		return
	}
	results, err := branchworktree.Clean(ctx, branchworktree.CleanOptions{
		DevsyConfig: devsyConfig,
		Owner:       cmd.Owner,
		Repository:  cmd.worktree.Repository,
		Exclude:     current,
		SkipRunning: true,
	})
	if err != nil {
		log.Warnf("clean up merged branches: %v", err)
	}
	for _, result := range results {
		switch result.Result {
		case branchworktree.Removed:
			_, _ = fmt.Fprintf(os.Stderr, "Removed workspace %s, branch %s is merged\n",
				result.Workspace, result.Branch)
		case branchworktree.RemovedWorkspace:
			_, _ = fmt.Fprintf(os.Stderr, "Removed workspace %s but kept %s: %s\n",
				result.Workspace, result.Folder, result.Detail)
		}
	}
}
