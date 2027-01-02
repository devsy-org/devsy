package branchworktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/agentprobe"
	"github.com/devsy-org/devsy/internal/platform"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcontainerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	shellquote "github.com/kballard/go-shellquote"
)

const (
	Removed          = "removed"
	RemovedWorkspace = "removed, folder kept"
	WouldRemove      = "would remove"
	Kept             = "kept"
	Failed           = "failed"
)

var errNoLongerClean = errors.New("the branch or its folder changed, so nothing was removed")

type CleanOptions struct {
	DevsyConfig    *config.Config
	Owner          platform.OwnerFilter
	Repository     string
	Exclude        string
	Workspaces     []string
	SkipRunning    bool
	DryRun         bool
	IncludeIgnored bool
}

type outcome struct {
	result string
	detail string
}

func kept(detail string) outcome {
	return outcome{result: Kept, detail: detail}
}

type Result struct {
	Workspace string `json:"workspace"`
	Branch    string `json:"branch"`
	Folder    string `json:"folder"`
	Result    string `json:"result"`
	Detail    string `json:"detail,omitempty"`
	Remove    string `json:"remove,omitempty"`
}

func Clean(ctx context.Context, options CleanOptions) ([]Result, error) {
	all, err := workspace.List(ctx, options.DevsyConfig, true, options.Owner)
	if err != nil {
		return nil, err
	}
	everywhere, err := everyContext(options.DevsyConfig)
	if err != nil {
		return nil, err
	}
	results := []Result{}
	var failures []error
	for _, entry := range all {
		if !options.selects(entry) {
			continue
		}
		result := Result{
			Workspace: entry.ID,
			Branch:    entry.Worktree.Branch,
			Folder:    entry.Worktree.Path,
		}
		done, err := options.clean(ctx, entry, everywhere)
		result.Result, result.Detail = done.result, done.detail
		if err != nil {
			result.Result, result.Detail = Failed, err.Error()
			failures = append(failures, fmt.Errorf("clean up %s: %w", entry.ID, err))
		}
		if result.Result == Kept {
			result.Remove = removeCommand(entry)
		}
		results = append(results, result)
	}
	return results, errors.Join(failures...)
}

func everyContext(devsyConfig *config.Config) ([]*provider.Workspace, error) {
	var all []*provider.Workspace
	for name := range devsyConfig.Contexts {
		found, err := workspace.ListLocalWorkspaces(name, true)
		if err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	return all, nil
}

func removeCommand(entry *provider.Workspace) string {
	devsy := "devsy"
	if home := os.Getenv(config.EnvHome); home != "" {
		devsy += " --home " + shellquote.Join(home)
	}
	return fmt.Sprintf("%s --context %s workspace delete %s && git -C %s worktree remove %s",
		devsy,
		shellquote.Join(entry.Context),
		entry.ID,
		shellquote.Join(entry.Worktree.Repository),
		shellquote.Join(entry.Worktree.Path))
}

func (o CleanOptions) selects(entry *provider.Workspace) bool {
	if entry.Worktree == nil || entry.IsPlatform() || entry.ID == o.Exclude {
		return false
	}
	if o.Repository != "" && !samePath(o.Repository, entry.Worktree.Repository) {
		return false
	}
	return len(o.Workspaces) == 0 || slices.Contains(o.Workspaces, entry.ID)
}

func worktreeOf(entry *provider.Workspace) Worktree {
	return Worktree{
		Repository: entry.Worktree.Repository,
		Path:       entry.Worktree.Path,
		Branch:     entry.Worktree.Branch,
		Base:       entry.Worktree.Base,
	}
}

func (o CleanOptions) clean(
	ctx context.Context,
	entry *provider.Workspace,
	all []*provider.Workspace,
) (outcome, error) {
	if reason := unsafeFolder(entry, all); reason != "" {
		return kept(reason), nil
	}
	state, err := Inspect(ctx, worktreeOf(entry))
	if err != nil {
		return outcome{}, err
	}
	if !state.Merged || state.Kept != "" {
		return kept(state.Kept), nil
	}
	reason, err := o.inUse(ctx, entry)
	if err != nil || reason != "" {
		return kept(reason), err
	}
	if o.DryRun {
		return o.preview(state), nil
	}
	return o.remove(ctx, entry)
}

func (o CleanOptions) preview(state State) outcome {
	would := outcome{result: WouldRemove}
	switch {
	case state.Ignored == "":
	case o.IncludeIgnored:
		would.detail = "including ignored files (" + state.Ignored + ")"
	default:
		would.detail = "the folder would be kept for its ignored files (" + state.Ignored + ")"
	}
	return would
}

func unsafeFolder(entry *provider.Workspace, all []*provider.Workspace) string {
	if !samePath(entry.Source.LocalFolder, entry.Worktree.Path) {
		return "the workspace's folder is missing or is not the worktree"
	}
	if slices.ContainsFunc(all, func(other *provider.Workspace) bool {
		return (other.ID != entry.ID || other.Context != entry.Context) &&
			containsPath(entry.Worktree.Path, other.Source.LocalFolder)
	}) {
		return "another workspace uses the same folder or one inside it"
	}
	result, err := provider.LoadWorkspaceResult(entry.Context, entry.ID)
	if err != nil || !mountsFolder(result, entry.Worktree.Path) {
		return "its files may live in the container rather than in the folder"
	}
	return ""
}

func mountsFolder(result *devcontainerconfig.Result, folder string) bool {
	if result == nil || result.SubstitutionContext == nil || result.MergedConfig == nil ||
		len(result.MergedConfig.DockerComposeFile) > 0 {
		return false
	}
	mount := devcontainerconfig.ParseMount(result.SubstitutionContext.WorkspaceMount)
	inside := path.Clean(result.SubstitutionContext.ContainerWorkspaceFolder)
	target := path.Clean(strings.Trim(mount.Target, `"'`))
	return mount.Type == "bind" && samePath(strings.Trim(mount.Source, `"'`), folder) &&
		(inside == target || strings.HasPrefix(inside, target+"/"))
}

func containsPath(folder, candidate string) bool {
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return false
	}
	for !samePath(resolved, folder) {
		parent := filepath.Dir(resolved)
		if parent == resolved {
			return false
		}
		resolved = parent
	}
	return true
}

func (o CleanOptions) inUse(ctx context.Context, entry *provider.Workspace) (string, error) {
	if workspace.StartInProgress(entry.Context, entry.ID) {
		return "it is starting", nil
	}
	client, err := workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: o.DevsyConfig, Args: []string{entry.ID}, Owner: o.Owner,
	})
	if err != nil {
		return "", err
	}
	status, err := client.Status(ctx, client2.StatusOptions{ContainerStatus: true})
	switch {
	case err != nil:
		return "", err
	case status == client2.StatusBusy:
		return "it is busy", nil
	case status != client2.StatusRunning:
		return "", nil
	case o.SkipRunning:
		return "it is running", nil
	}
	return agentTaskReason(ctx, agentprobe.Default(entry.Context), entry.ID), nil
}

func agentTaskReason(ctx context.Context, executor agentprobe.Executor, id string) string {
	task, err := agentprobe.ActiveTask(ctx, executor, id)
	switch {
	case err != nil:
		log.Debugf("check agent tasks in %s: %v", id, err)
		return "its agent tasks could not be checked"
	case task != "":
		return "agent task " + task + " is working"
	}
	return ""
}

func (o CleanOptions) remove(ctx context.Context, entry *provider.Workspace) (outcome, error) {
	_, err := workspace.Delete(ctx, workspace.DeleteOptions{
		DevsyConfig: o.DevsyConfig,
		Args:        []string{entry.ID},
		Owner:       o.Owner,
		StillWanted: func() error {
			current, err := provider.LoadWorkspaceConfig(entry.Context, entry.ID)
			if err != nil {
				return err
			}
			state, err := Inspect(ctx, worktreeOf(entry))
			if err != nil {
				return err
			}
			if current.UID != entry.UID || !state.Merged || state.Kept != "" {
				return errNoLongerClean
			}
			return o.stillStopped(ctx, entry)
		},
	})
	if errors.Is(err, errNoLongerClean) {
		return kept(err.Error()), nil
	}
	if err != nil {
		return outcome{}, err
	}
	return o.removeFolder(ctx, worktreeOf(entry))
}

func (o CleanOptions) stillStopped(ctx context.Context, entry *provider.Workspace) error {
	if !o.SkipRunning {
		return nil
	}
	client, err := workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: o.DevsyConfig, Args: []string{entry.ID}, Owner: o.Owner,
	})
	if err != nil {
		return err
	}
	status, err := client.Status(ctx, client2.StatusOptions{ContainerStatus: true})
	if err != nil {
		return err
	}
	if status == client2.StatusRunning || status == client2.StatusBusy {
		return errNoLongerClean
	}
	return nil
}

func (o CleanOptions) removeFolder(ctx context.Context, worktree Worktree) (outcome, error) {
	state, err := Inspect(ctx, worktree)
	if err != nil {
		return outcome{}, err
	}
	folderKept := outcome{result: RemovedWorkspace, detail: state.Kept}
	if !state.Merged || state.Kept != "" {
		return folderKept, nil
	}
	if state.Ignored != "" && !o.IncludeIgnored {
		folderKept.detail = "it has ignored files (" + state.Ignored + ")"
		return folderKept, nil
	}
	if err := Remove(ctx, worktree); err != nil {
		return outcome{}, fmt.Errorf(
			"the workspace is removed, but cleaning up its folder failed: %w",
			err,
		)
	}
	done := outcome{result: Removed}
	if state.Ignored != "" {
		done.detail = "deleted ignored files (" + state.Ignored + ")"
	}
	return done, nil
}
