package devcontainer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

const (
	gitPointerPrefix  = "gitdir: "
	gitWorktreesDir   = "worktrees"
	gitCommonDirFile  = "commondir"
	gitBackPointer    = "gitdir"
	gitWorktreeConfig = "config.worktree"
	gitModulesDir     = "modules"
)

type linkedWorktree struct {
	folder    string
	pointer   string
	gitDir    string
	commonDir string
}

type worktreeTargets struct {
	common  string
	gitDir  string
	pointer string
}

func (r *runner) addGitWorktreeMounts(p *resolveParams, options *driver.RunOptions) {
	access := r.gitWorktreeAccess()
	if access == provider.GitWorktreeAccessNone || r.localWorkspaceFolder == "" {
		return
	}
	mounts, err := r.gitWorktreeMounts(p, options, access)
	if err != nil {
		log.Warnf("Git will not work in this worktree: %v", err)
		return
	}
	options.Mounts = append(slices.Clone(options.Mounts), mounts...)
}

func (r *runner) gitWorktreeAccess() provider.GitWorktreeAccess {
	if r.workspaceConfig == nil || r.workspaceConfig.CLIOptions.GitWorktreeAccess == "" {
		return provider.GitWorktreeAccessLimited
	}
	return r.workspaceConfig.CLIOptions.GitWorktreeAccess
}

func (r *runner) gitWorktreeMounts(
	p *resolveParams,
	options *driver.RunOptions,
	access provider.GitWorktreeAccess,
) ([]*config.Mount, error) {
	worktree, err := findLinkedWorktree(r.localWorkspaceFolder)
	if err != nil || worktree == nil {
		return nil, err
	}
	if err := r.checkGitWorktreeSupport(p, options); err != nil {
		return nil, err
	}
	targets, err := worktree.targets(options.WorkspaceMount.Target)
	if err != nil {
		return nil, err
	}
	if coversTarget(options.Mounts, targets.common) {
		log.Debugf("a configured mount already covers %s", targets.common)
		return nil, nil
	}
	log.Infof("mounting the Git data of %s with %s access", worktree.commonDir, access)
	return worktree.mounts(targets, access)
}

func (r *runner) checkGitWorktreeSupport(p *resolveParams, options *driver.RunOptions) error {
	switch {
	case p.options.RestrictHostAccess:
		return errors.New("restricted workspaces cannot mount the main repository")
	case !r.supportsHostFileMounts():
		return errors.New("this provider cannot mount the main repository")
	case runtime.GOOS == goosWindows:
		return errors.New("linked worktrees are not mounted on Windows")
	case options.Dockerless:
		return errors.New("linked worktrees are not mounted with dockerless builds")
	case p.parsedConfig.Config.WorkspaceMount != nil || options.WorkspaceMount == nil:
		return errors.New("workspaceMount is set, so mount the main repository's .git yourself")
	default:
		return nil
	}
}

func (r *runner) supportsHostFileMounts() bool {
	files, ok := r.driver.(driver.HostFileMountDriver)
	return ok && files.SupportsHostFileMounts()
}

func findLinkedWorktree(folder string) (*linkedWorktree, error) {
	pointer, err := readGitPointer(filepath.Join(folder, ".git"))
	if err != nil || pointer == "" {
		return nil, err
	}
	gitDir, err := filepath.EvalSymlinks(resolveFrom(folder, pointer))
	if err != nil {
		return nil, fmt.Errorf("its Git directory %s is not on this machine: %w", pointer, err)
	}
	commonPointer, err := readCommonPointer(gitDir)
	if err != nil || commonPointer == "" {
		return nil, err
	}
	commonDir, err := filepath.EvalSymlinks(resolveFrom(gitDir, commonPointer))
	if err != nil {
		return nil, fmt.Errorf("resolve the main repository: %w", err)
	}
	worktree := &linkedWorktree{
		folder: folder, pointer: pointer, gitDir: gitDir, commonDir: commonDir,
	}
	if err := worktree.verify(); err != nil {
		return nil, err
	}
	return worktree, nil
}

func readCommonPointer(gitDir string) (string, error) {
	pointer, err := readGitPath(filepath.Join(gitDir, gitCommonDirFile))
	if errors.Is(err, fs.ErrNotExist) {
		pointer, err = "", nil
	}
	return pointer, err
}

func readGitPointer(file string) (string, error) {
	if !isRegularPointer(file) {
		return "", nil
	}
	content, err := readGitPath(file)
	if err != nil {
		return "", err
	}
	pointer, _ := strings.CutPrefix(content, gitPointerPrefix)
	if pointer == content {
		return "", nil
	}
	return pointer, nil
}

func isRegularPointer(file string) bool {
	info, err := os.Lstat(file)
	return err == nil && info.Mode().IsRegular()
}

func (w *linkedWorktree) verify() error {
	if filepath.Dir(w.gitDir) != filepath.Join(w.commonDir, gitWorktreesDir) {
		return fmt.Errorf("%s is not a worktree of %s", w.gitDir, w.commonDir)
	}
	back, err := readGitPath(filepath.Join(w.gitDir, gitBackPointer))
	if err != nil {
		return err
	}
	if !sameFile(resolveFrom(w.gitDir, back), filepath.Join(w.folder, ".git")) {
		return fmt.Errorf("%s belongs to another folder; run git worktree repair", w.gitDir)
	}
	if !isFile(filepath.Join(w.commonDir, "HEAD")) ||
		!isRealDir(filepath.Join(w.commonDir, "objects")) ||
		!isRealDir(filepath.Join(w.commonDir, "refs")) {
		return fmt.Errorf("%s is not a Git repository", w.commonDir)
	}
	return nil
}

func (w *linkedWorktree) targets(containerFolder string) (worktreeTargets, error) {
	gitDir := path.Clean(filepath.ToSlash(w.pointer))
	if !path.IsAbs(gitDir) {
		gitDir = path.Join(containerFolder, gitDir)
	}
	targets := worktreeTargets{
		common:  path.Dir(path.Dir(gitDir)),
		gitDir:  gitDir,
		pointer: path.Join(containerFolder, ".git"),
	}
	switch {
	case path.Base(path.Dir(gitDir)) != gitWorktreesDir || targets.common == "/":
		return targets, fmt.Errorf("cannot place %s in the container", w.pointer)
	case pathContains(containerFolder, targets.common) || pathContains(targets.common, containerFolder):
		return targets, fmt.Errorf("%s overlaps the workspace folder", targets.common)
	case strings.Contains(w.commonDir+targets.common+w.folder+targets.pointer, ","):
		return targets, errors.New("a path with a comma cannot be mounted")
	default:
		return targets, nil
	}
}

type worktreeMounts struct {
	mounts []*config.Mount
	err    error
}

func (m *worktreeMounts) protectFile(source, target string) {
	m.protect(source, target, fs.FileMode.IsRegular)
}

func (m *worktreeMounts) protectDir(source, target string) {
	m.protect(source, target, fs.FileMode.IsDir)
}

func (m *worktreeMounts) protect(source, target string, expected func(fs.FileMode) bool) {
	info, err := os.Lstat(source)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return
	case err != nil:
		m.err = errors.Join(m.err, err)
	case !expected(info.Mode()):
		m.err = errors.Join(m.err, fmt.Errorf("%s is a link or the wrong type of file", source))
	default:
		m.readOnly(source, target)
	}
}

func (m *worktreeMounts) writable(source, target string) {
	m.mounts = append(m.mounts, &config.Mount{Type: "bind", Source: source, Target: target})
}

func (m *worktreeMounts) readOnly(source, target string) {
	m.writable(source, target)
	m.mounts[len(m.mounts)-1].Other = []string{"readonly"}
}

func (w *linkedWorktree) mounts(
	targets worktreeTargets,
	access provider.GitWorktreeAccess,
) ([]*config.Mount, error) {
	if err := w.createPlaceholders(); err != nil {
		return nil, err
	}
	result := &worktreeMounts{}
	addAccessMounts := w.addLimitedMounts
	if access == provider.GitWorktreeAccessFull {
		addAccessMounts = w.addFullMounts
	}
	if err := addAccessMounts(result, targets); err != nil {
		return nil, err
	}
	w.addProtectedMounts(result, targets)
	if result.err != nil {
		return nil, result.err
	}
	return result.mounts, nil
}

func (w *linkedWorktree) createPlaceholders() error {
	if err := createIfMissing(filepath.Join(w.gitDir, gitWorktreeConfig)); err != nil {
		return err
	}
	err := os.Mkdir(filepath.Join(w.gitDir, gitModulesDir), 0o750)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create the submodule folder: %w", err)
	}
	return nil
}

func (w *linkedWorktree) addLimitedMounts(result *worktreeMounts, targets worktreeTargets) error {
	if err := os.MkdirAll(filepath.Join(w.commonDir, "logs"), 0o750); err != nil {
		return fmt.Errorf("create the reflog folder: %w", err)
	}
	result.readOnly(w.commonDir, targets.common)
	for _, name := range []string{"objects", "refs", "logs", "reftable", "lfs", "rr-cache"} {
		if source := filepath.Join(w.commonDir, name); isRealDir(source) {
			result.writable(source, path.Join(targets.common, name))
		}
	}
	result.writable(w.gitDir, targets.gitDir)
	return nil
}

func (w *linkedWorktree) addFullMounts(result *worktreeMounts, targets worktreeTargets) error {
	if err := os.MkdirAll(filepath.Join(w.commonDir, "hooks"), 0o750); err != nil {
		return fmt.Errorf("create the hooks folder: %w", err)
	}
	result.writable(w.commonDir, targets.common)
	for _, name := range []string{"config", gitWorktreeConfig} {
		result.protectFile(filepath.Join(w.commonDir, name), path.Join(targets.common, name))
	}
	for _, name := range []string{"hooks", gitModulesDir, gitWorktreesDir} {
		result.protectDir(filepath.Join(w.commonDir, name), path.Join(targets.common, name))
	}
	result.writable(w.gitDir, targets.gitDir)
	return nil
}

func (w *linkedWorktree) addProtectedMounts(result *worktreeMounts, targets worktreeTargets) {
	for _, name := range []string{gitCommonDirFile, gitBackPointer, gitWorktreeConfig} {
		result.protectFile(filepath.Join(w.gitDir, name), path.Join(targets.gitDir, name))
	}
	result.protectDir(
		filepath.Join(w.gitDir, gitModulesDir),
		path.Join(targets.gitDir, gitModulesDir),
	)
	result.protectFile(filepath.Join(w.folder, ".git"), targets.pointer)
}

func removeGitWorktreePlaceholder(folder string) {
	worktree, err := findLinkedWorktree(folder)
	if err != nil || worktree == nil {
		return
	}
	if err := os.Remove(filepath.Join(worktree.gitDir, gitModulesDir)); err != nil {
		log.Debugf("keeping the worktree submodule folder: %v", err)
	}
}

func coversTarget(mounts []*config.Mount, target string) bool {
	return slices.ContainsFunc(mounts, func(mount *config.Mount) bool {
		return mount != nil && mount.Target != "" &&
			(pathContains(path.Clean(mount.Target), target) ||
				pathContains(target, path.Clean(mount.Target)))
	})
}

func readGitPath(file string) (string, error) {
	content, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(content), "\r\n"), nil
}

func resolveFrom(base, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	return filepath.Join(base, target)
}

func createIfMissing(file string) error {
	created, err := os.OpenFile(filepath.Clean(file), os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create %s: %w", file, err)
	}
	return created.Close()
}

func sameFile(first, second string) bool {
	a, errA := os.Stat(first)
	b, errB := os.Stat(second)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func isFile(file string) bool {
	info, err := os.Stat(file)
	return err == nil && info.Mode().IsRegular()
}

func isRealDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir()
}
