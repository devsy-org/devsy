package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/gitcredentials"
	"github.com/devsy-org/devsy/internal/homedir"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/moby/patternmatcher/ignorefile"
)

var extraSearchLocations = []string{
	"/home/devsy/" + config.ConfigDirName + "/agent",
	"/opt/devsy/agent",
	"/var/lib/devsy/agent",
	config.ContainerDataDir + "/agent",
}

var ErrFindAgentHomeDir = errors.New("could not find devsy home directory")

func findDir(agentDir string, validate func(path string) bool) string {
	if agentDir != "" {
		if validate(agentDir) {
			return agentDir
		}
		return ""
	}

	if home := os.Getenv(config.EnvHome); home != "" {
		agentDir := filepath.Join(home, "agent")
		if validate(agentDir) {
			return agentDir
		}
		return ""
	}

	for _, dir := range candidateAgentDirs() {
		if validate(dir) {
			return dir
		}
	}
	return ""
}

func candidateAgentDirs() []string {
	var dirs []string
	if home := os.Getenv(config.EnvHome); home != "" {
		dirs = append(dirs, filepath.Join(home, "agent"))
	} else if home, _ := homedir.UserHomeDir(); home != "" {
		dirs = append(dirs, filepath.Join(home, config.ConfigDirName, "agent"))
	}
	if root, _ := command.GetHome("root"); root != "" {
		dirs = append(dirs, filepath.Join(root, config.ConfigDirName, "agent"))
	}
	if execPath, _ := os.Executable(); execPath != "" {
		dirs = append(dirs, filepath.Join(filepath.Dir(execPath), "agent"))
	}
	return append(dirs, extraSearchLocations...)
}

func FindAgentHomeDir(agentDir string) (string, error) {
	homeDir := findDir(agentDir, isDevsyHome)
	if homeDir != "" {
		return homeDir, nil
	}

	return "", ErrFindAgentHomeDir
}

func isDevsyHome(dir string) bool {
	// #nosec G703 -- read-only existence probe of a derived agent path.
	_, err := os.Stat(filepath.Join(dir, "contexts"))
	return err == nil
}

func PrepareAgentHomeDir(agentDir string) (string, error) {
	homeDir, err := FindAgentHomeDir(agentDir)
	if err == nil {
		return homeDir, nil
	}

	execDir := findDir(agentDir, func(path string) bool {
		ok, _ := isDirExecutable(path)
		return ok
	})
	if execDir != "" {
		return execDir, nil
	}

	if agentDir != "" {
		_, err := isDirExecutable(agentDir)
		return "", err
	}

	return "", errors.New("could not find an executable directory")
}

func isDirExecutable(dir string) (bool, error) {
	if !filepath.IsAbs(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return false, err
		}
		dir = abs
	}

	// #nosec G301,G703 -- TODO Consider using a more secure permission setting and ownership if needed.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	return dirAllowsExec(dir)
}

func GetAgentWorkspaceContentDir(workspaceDir string) string {
	return filepath.Join(workspaceDir, "content")
}

func GetAgentBinariesDirFromWorkspaceDir(workspaceDir string) (string, error) {
	_, err := os.Stat(workspaceDir)
	if err == nil {
		return filepath.Join(workspaceDir, "binaries"), nil
	}

	return "", os.ErrNotExist
}

var containerDetector = isLikelyContainer

func IsHostAgentInvocation(agentDir string) bool {
	if agentDir != "" {
		return false
	}
	return !containerDetector()
}

// resolveAgentWorkspaceDir returns the workspace dir for an invocation without
// checking that it exists. Host invocations use the provider layout
// (.../workspaces/<id>/agent); container invocations use
// <home>/contexts/<ctx>/workspaces/<id>. prepareHome selects
// PrepareAgentHomeDir (create) over FindAgentHomeDir (lookup).
func resolveAgentWorkspaceDir(
	agentDir, context, workspaceID string,
	prepareHome bool,
) (string, error) {
	if context == "" {
		context = config.DefaultContext
	}
	for _, elem := range []string{context, workspaceID} {
		if err := config.ValidatePathElement(elem); err != nil {
			return "", err
		}
	}
	if IsHostAgentInvocation(agentDir) {
		workspaceDir, err := provider2.GetWorkspaceAgentDir(context, workspaceID)
		if err != nil {
			return "", err
		}
		return workspaceDir, nil
	}

	findHome := FindAgentHomeDir
	if prepareHome {
		findHome = PrepareAgentHomeDir
	}
	homeDir, err := findHome(agentDir)
	if err != nil {
		return "", err
	}

	return filepath.Join(homeDir, "contexts", context, "workspaces", workspaceID), nil
}

func GetAgentBinariesDir(agentDir, context, workspaceID string) (string, error) {
	workspaceDir, err := resolveAgentWorkspaceDir(agentDir, context, workspaceID, false)
	if err != nil {
		return "", err
	}
	return GetAgentBinariesDirFromWorkspaceDir(workspaceDir)
}

func GetAgentWorkspaceDir(agentDir, context, workspaceID string) (string, error) {
	workspaceDir, err := resolveAgentWorkspaceDir(agentDir, context, workspaceID, false)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(workspaceDir); statErr != nil {
		return "", os.ErrNotExist
	}
	return workspaceDir, nil
}

func CreateAgentWorkspaceDir(agentDir, context, workspaceID string) (string, error) {
	workspaceDir, err := resolveAgentWorkspaceDir(agentDir, context, workspaceID, true)
	if err != nil {
		return "", err
	}

	// #nosec G301 -- TODO Consider using a more secure permission setting and ownership if needed.
	err = os.MkdirAll(workspaceDir, 0o755)
	if err != nil {
		return "", err
	}

	return workspaceDir, nil
}

type CloneWorkspaceParams struct {
	Source           *provider2.WorkspaceSource
	Agent            provider2.ContainerAgentConfig
	WorkspaceDir     string
	Helper           string
	Git              provider2.GitCheckoutOptions
	OverwriteContent bool
	Reporter         status.Reporter
}

func CloneRepositoryForWorkspace(ctx context.Context, p CloneWorkspaceParams) error {
	return status.Run(
		ctx,
		p.Reporter,
		status.Operation{Phase: status.PhaseCloningRepository},
		func(ctx context.Context) error {
			return cloneRepositoryForWorkspace(ctx, p)
		},
	)
}

func cloneRepositoryForWorkspace(ctx context.Context, p CloneWorkspaceParams) error {
	logCloneSource(p.Source)
	defer removeGitCredentialHelper(ctx, p.Helper, p.WorkspaceDir)

	if err := ensureGit(ctx, p.Agent); err != nil {
		return err
	}

	if p.OverwriteContent {
		if err := removeDirContents(p.WorkspaceDir); err != nil {
			return fmt.Errorf("cleanup workspace: %w", err)
		}
	}

	if err := cloneViaGit(ctx, p); err != nil {
		return err
	}

	log.Debug("cloned repository")
	return applyDevsyIgnore(p.WorkspaceDir)
}

func logCloneSource(source *provider2.WorkspaceSource) {
	log.Debug("cloning repository")
	log.Debugf("URL: %s", source.GitRepository)
	if source.GitBranch != "" {
		log.Debugf("branch: %s", source.GitBranch)
	}
	if source.GitCommit != "" {
		log.Debugf("commit: %s", source.GitCommit)
	}
	if source.GitSubPath != "" {
		log.Debugf("subpath: %s", source.GitSubPath)
	}
	if source.GitPRReference != "" {
		log.Debugf("PR: %s", source.GitPRReference)
	}
}

func removeGitCredentialHelper(ctx context.Context, helper, workspaceDir string) {
	if helper == "" {
		return
	}
	gitConfigPath := gitcredentials.GetLocalGitConfigPath(workspaceDir)
	if _, err := os.Stat(gitConfigPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Errorf("stat git config: %v", err)
		}
		return
	}
	if err := gitcredentials.RemoveHelperFromPath(ctx, gitConfigPath); err != nil {
		log.Errorf("remove git credential helper: %v", err)
	}
}

func ensureGit(ctx context.Context, agentConfig provider2.ContainerAgentConfig) error {
	if command.Exists("git") {
		return nil
	}
	if agentConfig.IsLocal() {
		return errors.New("git not installed: install git and add it to PATH")
	}
	return git.InstallBinary(ctx)
}

func cloneViaGit(ctx context.Context, p CloneWorkspaceParams) error {
	gitInfo := &git.GitInfo{
		Repository: p.Source.GitRepository,
		Branch:     p.Source.GitBranch,
		Commit:     p.Source.GitCommit,
		PR:         p.Source.GitPRReference,
		SubPath:    p.Source.GitSubPath,
	}
	repo := git.At(p.WorkspaceDir,
		git.WithStrictHostKeyChecking(p.Git.StrictHostKeyChecking))
	gitOpts := getGitOptions(p.Git, p.Agent)
	if err := repo.CloneFromInfo(ctx, gitInfo, p.Helper, gitOpts...); err != nil {
		return failedClone(p.WorkspaceDir, "clone repository", err)
	}
	return nil
}

func failedClone(workspaceDir, label string, cloneErr error) error {
	if cleanupErr := cleanupWorkspaceDir(workspaceDir); cleanupErr != nil {
		return fmt.Errorf("%s: %w, cleanup workspace: %w", label, cloneErr, cleanupErr)
	}
	return fmt.Errorf("%s: %w", label, cloneErr)
}

func applyDevsyIgnore(workspaceDir string) error {
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(config.IgnoreFileName)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	excludes, err := ignorefile.ReadAll(f)
	if err != nil {
		log.Warnf("%s is invalid: %v", config.IgnoreFileName, err)
		return nil
	}
	for _, exclude := range excludes {
		removeIgnoredPath(root, exclude)
	}
	log.Debugf("ignoring files from %s: %v", config.IgnoreFileName, excludes)
	return nil
}

func removeIgnoredPath(root *os.Root, exclude string) {
	name := filepath.FromSlash(exclude)
	if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
		log.Warnf(
			"skipping %q in %s: it is not a path inside the repository",
			exclude, config.IgnoreFileName,
		)
		return
	}
	if err := root.RemoveAll(name); err != nil {
		log.Warnf("skipping %q in %s: %v", exclude, config.IgnoreFileName, err)
	}
}

func getGitOptions(
	options provider2.GitCheckoutOptions,
	agentConfig provider2.ContainerAgentConfig,
) []git.Option {
	var gitOpts []git.Option
	if options.CloneStrategy != "" {
		gitOpts = append(gitOpts, git.WithCloneStrategy(options.CloneStrategy))
	}
	gitOpts = append(gitOpts, git.WithLFSMode(options.LFSMode))
	gitOpts = append(gitOpts, git.WithAllowLFSInstall(!agentConfig.IsLocal()))
	if options.RecursiveSubmodules {
		gitOpts = append(gitOpts, git.WithRecursiveSubmodules())
	}
	return gitOpts
}

func cleanupWorkspaceDir(workspaceDir string) error {
	return os.RemoveAll(workspaceDir)
}

func removeDirContents(dirPath string) error {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		entryPath := filepath.Join(dirPath, entry.Name())
		if entry.IsDir() {
			err = os.RemoveAll(entryPath)
		} else {
			err = os.Remove(entryPath)
		}
		if err != nil {
			return err
		}
	}

	return nil
}
