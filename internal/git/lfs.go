package git

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/log"
)

var lfsFilterMarker = []byte("filter=lfs")

// GIT_LFS_SKIP_SMUDGE is read by the git-lfs binary itself, so it's no help
// when that binary is missing; disable the filter driver instead.
var lfsDisableFilterArgs = []string{
	flagConfig, "filter.lfs.process=",
	flagConfig, "filter.lfs.smudge=cat",
	flagConfig, "filter.lfs.clean=cat",
	flagConfig, "filter.lfs.required=false",
}

func cloneArgsForLFS() []string {
	if !command.Exists(binGitLFS) {
		log.Info(
			"git-lfs not found, disabling LFS filters for clone; LFS files will be pointer stubs",
		)
		return lfsDisableFilterArgs
	}
	return nil
}

func cloneEnvForLFS() []string {
	if command.Exists(binGitLFS) {
		return []string{"GIT_LFS_SKIP_SMUDGE=1"}
	}
	return nil
}

// submoduleArgsForLFS is cloneArgsForLFS as global `git -c` options, which
// `git submodule update` needs ahead of the subcommand.
func submoduleArgsForLFS() []string {
	var args []string
	overrides := cloneArgsForLFS()
	for i := 0; i+1 < len(overrides); i += 2 {
		args = append(args, "-c", overrides[i+1])
	}
	return args
}

// submoduleEnvForLFS skips smudge on the deferred submodule update unless the
// mode downloads LFS content.
func submoduleEnvForLFS(mode LFSMode) []string {
	if mode == LFSSkip || mode == LFSSetupOnly {
		return cloneEnvForLFS()
	}
	return nil
}

// lfsInstaller is overridable in tests.
var lfsInstaller = InstallLFS

// SetupLFS configures Git LFS in the repository.
func (r *Repo) SetupLFS(ctx context.Context, mode LFSMode, allowInstall bool) {
	if mode == LFSSkip {
		return
	}
	if !repoUsesLFS(r.path) {
		return
	}

	if !command.Exists(binGitLFS) && !ensureLFSBinary(ctx, allowInstall) {
		return
	}

	if err := r.lfs(ctx, "install", "--local"); err != nil {
		log.Warnf("git-lfs install failed, LFS files may be pointer stubs: %v", err)
		return
	}

	if mode == LFSSetupOnly {
		return
	}

	if err := r.lfs(ctx, "pull"); err != nil {
		log.Warnf("git-lfs pull failed, LFS files may be pointer stubs: %v", err)
	}
}

// ensureLFSBinary installs git-lfs when allowInstall is set, reporting
// whether the binary is now available.
func ensureLFSBinary(ctx context.Context, allowInstall bool) bool {
	if !allowInstall {
		log.Info(
			"repository uses git-lfs but the binary is not installed, LFS files will be pointer stubs",
		)
		return false
	}
	if err := lfsInstaller(ctx); err != nil {
		log.Warnf(
			"repository uses git-lfs but it could not be installed, LFS files will be pointer stubs: %v",
			err,
		)
		return false
	}
	return true
}

// lfs runs a `git lfs <args...>` subcommand in the repository, returning any
// captured output alongside the error for diagnostics.
func (r *Repo) lfs(ctx context.Context, args ...string) error {
	res, err := r.run(ctx, append([]string{"lfs"}, args...)...)
	if err != nil {
		return lfsFailure(res, err, append(os.Environ(), r.env...))
	}
	return nil
}

type lfsError struct {
	message string
	err     error
}

func (e *lfsError) Error() string { return e.message }

func (e *lfsError) Unwrap() error { return e.err }

func lfsFailure(res RunResult, err error, environment []string) error {
	cause := err
	stderr := res.Stderr
	if commandErr, ok := err.(*CommandError); ok {
		cause = &CommandError{
			Args:     commandErr.Args,
			ExitCode: commandErr.ExitCode,
			Err:      commandErr.Err,
		}
		if len(stderr) == 0 {
			stderr = []byte(commandErr.Stderr)
		}
	}
	output := joinLFSStreams(res.Stdout, stderr)
	masked := command.WrapCommandErrorWithEnvironment(output, cause, environment)
	return &lfsError{message: lfsExitDisplay(masked.Error(), err), err: err}
}

func lfsExitDisplay(display string, err error) string {
	commandErr, ok := err.(*CommandError)
	if !ok || commandErr.ExitCode <= 0 {
		return display
	}
	status := fmt.Sprintf("exit status %d", commandErr.ExitCode)
	if display == status || strings.HasSuffix(display, "\n"+status) {
		return display
	}
	if len(display)+len(status)+1 > 64<<10 {
		return status
	}
	return display + "\n" + status
}

// joinLFSStreams keeps a folded header continuation attached to the stdout line
// it continues, and otherwise starts stderr on its own line so a leading JSON
// record is not read as the tail of an unterminated stdout line.
func joinLFSStreams(stdout, stderr []byte) []byte {
	output := slices.Clone(stdout)
	if len(output) > 0 && output[len(output)-1] != '\n' && !continuesLine(stderr) {
		output = append(output, '\n')
	}
	return append(output, stderr...)
}

func continuesLine(stderr []byte) bool {
	if len(stderr) == 0 || (stderr[0] != ' ' && stderr[0] != '\t') {
		return false
	}
	head := bytes.TrimLeft(stderr, " \t")
	return !diagnosticredact.LooksLikeStructuredJSON(string(head[:min(len(head), 64)]))
}

// lfsDetectMaxDepth bounds how deep repoUsesLFS descends looking for .gitattributes.
const lfsDetectMaxDepth = 6

// repoUsesLFS reports whether any .gitattributes file within lfsDetectMaxDepth
// levels of the worktree declares an LFS filter.
func repoUsesLFS(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return lfsDirAction(root, path, d)
		}
		if d.Name() == gitAttributesFile && declaresLFSFilter(path) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// lfsDirAction returns filepath.SkipDir for directories repoUsesLFS must not enter.
func lfsDirAction(root, path string, d fs.DirEntry) error {
	if d.Name() == ".git" || dirDepth(root, path) > lfsDetectMaxDepth {
		return filepath.SkipDir
	}
	return nil
}

// declaresLFSFilter reports whether the .gitattributes file at path is readable
// and declares an LFS filter.
func declaresLFSFilter(path string) bool {
	// #nosec G304,G122 -- path is within the freshly cloned worktree we control
	data, err := os.ReadFile(path)
	return err == nil && bytes.Contains(data, lfsFilterMarker)
}

// dirDepth returns how many directory levels dir is below root (root itself is 0).
func dirDepth(root, dir string) int {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator)) + 1
}
