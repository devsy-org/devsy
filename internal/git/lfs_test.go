package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/command"
	"gotest.tools/assert"
	"gotest.tools/assert/cmp"
)

var lfsPullArgs = []string{"lfs", "pull"}

const (
	lfsFoldedFixtureValue = "synthetic-lfs-folded-value"
	lfsDiagnosticDetail   = "public Git LFS detail"
)

type lfsSplitRunner struct{ err error }

func (r lfsSplitRunner) Run(context.Context, RunOptions) (RunResult, error) {
	return RunResult{
		Stdout: []byte("Authorization:\n"),
		Stderr: []byte(" Bearer " + lfsFoldedFixtureValue + "\n\n" + lfsDiagnosticDetail),
	}, r.err
}

func TestLFSFailureMasksFoldedOutputAcrossStreams(t *testing.T) {
	cause := errors.New("fixture LFS process failure")
	repo := At(t.TempDir(), WithRunner(lfsSplitRunner{err: cause}))
	err := repo.lfs(t.Context(), "pull")
	assert.Assert(t, errors.Is(err, cause))
	assert.Assert(t, cmp.Contains(err.Error(), lfsDiagnosticDetail))
	assert.Assert(t, !strings.Contains(err.Error(), lfsFoldedFixtureValue))
	assert.NilError(t, At(t.TempDir(), WithRunner(lfsSplitRunner{})).lfs(t.Context(), "pull"))
}

type lfsCommandErrorRunner struct{ cause error }

func (r lfsCommandErrorRunner) Run(context.Context, RunOptions) (RunResult, error) {
	stderr := "Authorization:\n Bearer " + lfsFoldedFixtureValue + "\n\n" + lfsDiagnosticDetail
	return RunResult{Stderr: []byte(stderr)}, &CommandError{
		Args:     lfsPullArgs,
		ExitCode: 2,
		Stderr:   stderr,
		Err:      r.cause,
	}
}

func TestLFSFailureMasksStderrCarriedByTheCommandError(t *testing.T) {
	cause := errors.New("fixture LFS process failure")
	repo := At(t.TempDir(), WithRunner(lfsCommandErrorRunner{cause: cause}))
	err := repo.lfs(t.Context(), "pull")
	assert.Assert(t, errors.Is(err, cause))
	var commandErr *CommandError
	assert.Assert(t, errors.As(err, &commandErr))
	assert.Equal(t, 2, commandErr.ExitCode)
	assert.Equal(t, 1, strings.Count(err.Error(), lfsDiagnosticDetail))
	assert.Assert(t, cmp.Contains(err.Error(), lfsDiagnosticDetail))
	assert.Assert(t, !strings.Contains(err.Error(), lfsFoldedFixtureValue))
}

type lfsJSONStderrRunner struct {
	result RunResult
	err    error
}

func (r lfsJSONStderrRunner) Run(context.Context, RunOptions) (RunResult, error) {
	return r.result, r.err
}

func TestLFSFailureMasksJSONStderrRecordCarriedByTheCommandError(t *testing.T) {
	const stderr = "{\"Cookie\":\"synthetic-lfs-cookie\"}\npublic lfs tail\n"
	original := &CommandError{
		Args:     lfsPullArgs,
		ExitCode: 23,
		Stderr:   stderr,
		Err:      errors.New("exit status 23"),
	}
	repo := At(t.TempDir(), WithRunner(lfsJSONStderrRunner{
		result: RunResult{Stderr: []byte(stderr)},
		err:    original,
	}))
	err := repo.lfs(t.Context(), "pull")
	assert.Assert(t, !strings.Contains(err.Error(), "synthetic-lfs-cookie"))
	assert.Assert(t, !strings.Contains(err.Error(), "public lfs tail"))
	assert.Assert(t, cmp.Contains(err.Error(), "exit status 23"))
	var commandErr *CommandError
	assert.Assert(t, errors.As(err, &commandErr))
	assert.Equal(t, stderr, commandErr.Stderr)
}

func TestLFSFailureKeepsRunnerStderrThatTheErrorDoesNotCarry(t *testing.T) {
	repo := At(t.TempDir(), WithRunner(lfsJSONStderrRunner{
		result: RunResult{Stderr: []byte("public runner detail")},
		err:    &CommandError{Args: lfsPullArgs, Err: errors.New("fixture")},
	}))
	err := repo.lfs(t.Context(), "pull")
	assert.Assert(t, cmp.Contains(err.Error(), "public runner detail"))
	assert.Assert(t, cmp.Contains(err.Error(), "fixture"))
}

func TestLFSFailureStartsStderrJSONOnItsOwnLine(t *testing.T) {
	const stderr = "{\"Cookie\": \"synthetic-lfs-boundary-cookie\"}\npublic lfs tail\n"
	const progress = "Downloading LFS objects: 50%"
	for _, stdout := range []string{progress, progress + "\n"} {
		err := lfsFailure(
			RunResult{Stdout: []byte(stdout), Stderr: []byte(stderr)},
			errors.New("exit status 2"),
			nil,
		)
		assert.Assert(t, !strings.Contains(err.Error(), "synthetic-lfs-boundary-cookie"))
		assert.Assert(t, !strings.Contains(err.Error(), "public lfs tail"))
		assert.Assert(t, cmp.Contains(err.Error(), progress))
	}
}

func TestLFSFailureKeepsStderrOnlyTheCommandErrorCarries(t *testing.T) {
	err := lfsFailure(
		RunResult{},
		&CommandError{
			Args:   lfsPullArgs,
			Stderr: "public carried detail",
			Err:    errors.New("fixture"),
		},
		nil,
	)
	assert.Assert(t, cmp.Contains(err.Error(), "public carried detail"))
}

func TestLFSModeResolution(t *testing.T) {
	cases := []struct {
		name string
		opts []Option
		want LFSMode
	}{
		{"default is full", nil, LFSFull},
		{"explicit full", []Option{WithLFSMode(LFSFull)}, LFSFull},
		{"setup only", []Option{WithLFSMode(LFSSetupOnly)}, LFSSetupOnly},
		{"skip", []Option{WithLFSMode(LFSSkip)}, LFSSkip},
		{"WithSkipLFS maps to skip", []Option{WithLFSMode(LFSSkip)}, LFSSkip},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := newCloneConfig(tc.opts...).lfsMode; got != tc.want {
				t.Errorf("lfsMode = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCloneEnvForLFS(t *testing.T) {
	want := []string(nil)
	if command.Exists(binGitLFS) {
		want = []string{"GIT_LFS_SKIP_SMUDGE=1"}
	}
	assert.DeepEqual(t, want, cloneEnvForLFS())
}

func TestCloneArgsForLFS(t *testing.T) {
	var want []string
	if !command.Exists(binGitLFS) {
		want = lfsDisableFilterArgs
	}
	assert.DeepEqual(t, want, cloneArgsForLFS())
}

// lfsSubcommands returns the `lfs ...` invocations a fakeRunner recorded.
func lfsSubcommands(fake *fakeRunner) [][]string {
	var out [][]string
	for _, c := range fake.calls {
		if len(c.Args) > 0 && c.Args[0] == "lfs" {
			out = append(out, c.Args)
		}
	}
	return out
}

// newLFSRepo returns a temp worktree that declares LFS (so SetupLFS proceeds
// past detection) and a fakeRunner capturing its git invocations.
func newLFSRepo(t *testing.T) (string, *fakeRunner) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, gitAttributesFile),
		[]byte("*.bin filter=lfs diff=lfs merge=lfs -text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, &fakeRunner{}
}

func TestSetupLFSModeCommands(t *testing.T) {
	if !command.Exists(binGitLFS) {
		t.Skip("git-lfs not installed")
	}

	cases := []struct {
		name string
		mode LFSMode
		want []string // expected joined `lfs ...` subcommands
	}{
		{"full installs and pulls", LFSFull, []string{"lfs install --local", "lfs pull"}},
		{"setup-only installs, no pull", LFSSetupOnly, []string{"lfs install --local"}},
		{"skip does nothing", LFSSkip, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, fake := newLFSRepo(t)
			At(dir, WithRunner(fake)).SetupLFS(context.Background(), tc.mode, false)

			var got []string
			for _, args := range lfsSubcommands(fake) {
				got = append(got, strings.Join(args, " "))
			}
			assert.DeepEqual(t, tc.want, got)
		})
	}
}

func TestSetupLFSSkipsWhenBinaryMissingAndInstallNotAllowed(t *testing.T) {
	hideGitLFSFromPath(t)
	stubLFSInstaller(t, func(context.Context) error {
		t.Fatal("lfsInstaller must not be called when allowInstall is false")
		return nil
	})

	dir, fake := newLFSRepo(t)
	At(dir, WithRunner(fake)).SetupLFS(context.Background(), LFSFull, false)

	if got := lfsSubcommands(fake); got != nil {
		t.Errorf("lfs subcommands = %v, want none", got)
	}
}

func TestSetupLFSInstallsWhenBinaryMissingAndInstallAllowed(t *testing.T) {
	hideGitLFSFromPath(t)

	var called bool
	stubLFSInstaller(t, func(context.Context) error {
		called = true
		return errors.New("install unavailable in this environment")
	})

	dir, fake := newLFSRepo(t)
	At(dir, WithRunner(fake)).SetupLFS(context.Background(), LFSFull, true)

	if !called {
		t.Error("lfsInstaller was not called despite allowInstall being true")
	}
	if got := lfsSubcommands(fake); got != nil {
		t.Errorf("lfs subcommands = %v, want none (install failed)", got)
	}
}

func stubLFSInstaller(t *testing.T, fn func(context.Context) error) {
	t.Helper()
	original := lfsInstaller
	lfsInstaller = fn
	t.Cleanup(func() { lfsInstaller = original })
}

func hideGitLFSFromPath(t *testing.T) {
	t.Helper()

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found on PATH")
	}

	binDir := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(binDir, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
}

func TestRepoUsesLFS(t *testing.T) {
	cases := []struct {
		name     string
		files    map[string]string
		expected bool
	}{
		{
			name:     "no gitattributes",
			files:    map[string]string{"README.md": "hi"},
			expected: false,
		},
		{
			name:     "gitattributes without lfs",
			files:    map[string]string{gitAttributesFile: "*.txt text\n"},
			expected: false,
		},
		{
			name: "root gitattributes with lfs",
			files: map[string]string{
				gitAttributesFile: "*.bin filter=lfs diff=lfs merge=lfs -text\n",
			},
			expected: true,
		},
		{
			name: "nested gitattributes with lfs",
			files: map[string]string{
				"services/a/.gitattributes": "data/x.jsonl filter=lfs diff=lfs merge=lfs -text\n",
			},
			expected: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, content := range tc.files {
				p := filepath.Join(dir, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := repoUsesLFS(dir); got != tc.expected {
				t.Errorf("repoUsesLFS = %v, want %v", got, tc.expected)
			}
		})
	}
}

func TestRepoUsesLFSSkipsGitDir(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o750); err != nil {
		t.Fatal(err)
	}
	// A .gitattributes inside .git must not trigger detection.
	if err := os.WriteFile(
		filepath.Join(gitDir, gitAttributesFile),
		[]byte(lfsTrackedAttributes),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	if repoUsesLFS(dir) {
		t.Error("repoUsesLFS should ignore .git contents")
	}
}

func TestRepoUsesLFSRespectsMaxDepth(t *testing.T) {
	// A .gitattributes at exactly the max depth is found; one level deeper is not.
	atLimit := strings.Repeat("d/", lfsDetectMaxDepth)   // lfsDetectMaxDepth dirs deep
	tooDeep := strings.Repeat("d/", lfsDetectMaxDepth+1) // one level beyond the bound
	content := "x filter=lfs diff=lfs merge=lfs -text\n"

	cases := []struct {
		name     string
		rel      string
		expected bool
	}{
		{"at max depth", filepath.Join(filepath.FromSlash(atLimit), gitAttributesFile), true},
		{"beyond max depth", filepath.Join(filepath.FromSlash(tooDeep), gitAttributesFile), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, tc.rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := repoUsesLFS(dir); got != tc.expected {
				t.Errorf("repoUsesLFS = %v, want %v", got, tc.expected)
			}
		})
	}
}

// lfsTrackedAttributes is a .gitattributes body that declares an LFS filter.
const lfsTrackedAttributes = "x filter=lfs\n"

func writeLFSTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRepoUsesLFSIgnoresAnUnreadableGitattributesAndKeepsWalking(t *testing.T) {
	dir := writeLFSTree(t, map[string]string{
		"b/" + gitAttributesFile: lfsTrackedAttributes,
	})
	linkDanglingGitattributes(t, dir, "a")

	if !repoUsesLFS(dir) {
		t.Error("an unreadable .gitattributes must not stop the walk or hide a later match")
	}
}

func TestRepoUsesLFSDoesNotCountAnUnreadableGitattributesAsAMatch(t *testing.T) {
	dir := t.TempDir()
	linkDanglingGitattributes(t, dir, "a")

	if repoUsesLFS(dir) {
		t.Error("an unreadable .gitattributes declares no LFS filter")
	}
}

// linkDanglingGitattributes adds a .gitattributes under sub that fails to read,
// even when running as root.
func linkDanglingGitattributes(t *testing.T, dir, sub string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, sub), 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, sub, gitAttributesFile)
	if err := os.Symlink(filepath.Join(dir, "missing"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestRepoUsesLFSDescendsIntoADirectoryNamedGitattributes(t *testing.T) {
	cases := []struct {
		name     string
		files    map[string]string
		expected bool
	}{
		{
			name:     "directory without lfs",
			files:    map[string]string{gitAttributesFile + "/notes.txt": lfsTrackedAttributes},
			expected: false,
		},
		{
			name: "walk still descends into it",
			files: map[string]string{
				gitAttributesFile + "/" + gitAttributesFile: lfsTrackedAttributes,
			},
			expected: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := repoUsesLFS(writeLFSTree(t, tc.files)); got != tc.expected {
				t.Errorf("repoUsesLFS = %v, want %v", got, tc.expected)
			}
		})
	}
}

func TestDirDepth(t *testing.T) {
	root := filepath.FromSlash("/tmp/repo")
	cases := map[string]int{
		"/tmp/repo":         0,
		"/tmp/repo/a":       1,
		"/tmp/repo/a/b":     2,
		"/tmp/repo/a/b/c/d": 4,
	}
	for dir, want := range cases {
		if got := dirDepth(root, filepath.FromSlash(dir)); got != want {
			t.Errorf("dirDepth(%q) = %d, want %d", dir, got, want)
		}
	}
}
