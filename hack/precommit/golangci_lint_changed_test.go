package precommit

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	userTestSource = "package user\n\nimport (\n\t\"testing\"\n\n\t\"example.com/fixture/lib\"\n)\n\n" +
		"func TestUse(t *testing.T) { _ = lib.Exported() }\n"
	hookScript  = "golangci-lint-changed.sh"
	libSource   = "package lib\n\nfunc Exported() int { return 1 }\n"
	userSource  = "package user\n\nimport \"example.com/fixture/lib\"\n\nfunc Use() int { return lib.Exported() }\n"
	libFile     = "lib/lib.go"
	userFile    = "user/user.go"
	taggedFile  = "tagged/tagged.go"
	taggedSrc   = "//go:build never_set\n\npackage tagged\n"
	errcheckSrc = "package lib\n\nimport \"os\"\n\nfunc Exported() int { os.Remove(\"x\"); return 1 }\n"
)

// fixture is a git repository holding a small module. link points at it
// through a symlink, the way /tmp does on macOS.
type fixture struct {
	t    *testing.T
	real string
	link string
	env  []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the hook is a bash script")
	}
	for _, tool := range []string{"bash", "git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	base := t.TempDir()
	f := &fixture{t: t, real: filepath.Join(base, "real"), link: filepath.Join(base, "link")}
	require.NoError(t, os.MkdirAll(f.real, 0o750))
	require.NoError(t, os.Symlink(f.real, f.link))
	f.write("go.mod", "module example.com/fixture\n\ngo 1.22\n")
	f.write(libFile, libSource)
	f.write(userFile, userSource)
	f.write(taggedFile, taggedSrc)
	f.git("init", "-q")
	f.commit("base")
	return f
}

func (f *fixture) write(rel, content string) {
	f.t.Helper()
	path := filepath.Join(f.real, filepath.FromSlash(rel))
	require.NoError(f.t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(f.t, os.WriteFile(path, []byte(content), 0o600))
}

func (f *fixture) git(args ...string) {
	f.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = f.real
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.com",
		"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(f.t, err, string(out))
}

// runHook runs the hook from the symlinked path and returns its exit code and output.
func (f *fixture) runHook(files ...string) (code int, output string) {
	f.t.Helper()
	return f.runHookIn(f.link, files...)
}

// runHookIn runs the hook with dir as the working directory and as PWD.
func (f *fixture) runHookIn(dir string, files ...string) (code int, output string) {
	f.t.Helper()
	script, err := filepath.Abs(hookScript)
	require.NoError(f.t, err)
	cmd := exec.Command("bash", append([]string{script}, files...)...)
	cmd.Dir = dir
	cmd.Env = append(
		withoutPWD(os.Environ()),
		"PWD="+dir,
		"GOFLAGS=-mod=mod",
		"GOTOOLCHAIN=local",
	)
	cmd.Env = append(cmd.Env, f.env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	if err == nil {
		return 0, out.String()
	}
	var exit *exec.ExitError
	require.ErrorAs(f.t, err, &exit)
	return exit.ExitCode(), out.String()
}

// withoutPWD drops the inherited PWD. A PWD that does not name the working
// directory is ignored by the shell, which would hide the symlinked path.
func withoutPWD(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if !strings.HasPrefix(entry, "PWD=") {
			kept = append(kept, entry)
		}
	}
	return kept
}

// useFakeLinter puts a golangci-lint on PATH that records its arguments, and
// returns the file they are written to.
func (f *fixture) useFakeLinter() string {
	f.t.Helper()
	bin := f.t.TempDir()
	argsFile := filepath.Join(bin, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\n"
	require.NoError(f.t, os.WriteFile(filepath.Join(bin, "golangci-lint"), []byte(script), 0o700))
	f.env = append(f.env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func (f *fixture) commit(message string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "-m", message)
}

func requireLinter(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("golangci-lint"); err != nil {
		t.Skip("golangci-lint is not installed")
	}
}

func TestHookPassesAnUnchangedPackage(t *testing.T) {
	requireLinter(t)
	f := newFixture(t)
	f.write(
		libFile,
		libSource+"\n// Another is a new, correct function.\nfunc Another() int { return 2 }\n",
	)

	code, out := f.runHook(libFile)

	require.Zero(t, code, out)
}

func TestHookFailsWhenAStagedChangeBreaksADependentPackage(t *testing.T) {
	f := newFixture(t)
	f.write(libFile, "package lib\n")

	code, out := f.runHook(libFile)

	require.NotZero(t, code, "the hook must catch the break in package user: %s", out)
	require.Contains(t, out, "typecheck failed")
	require.Contains(t, out, "Exported", "the compiler error names the removed function")
}

func TestHookFailsWhenADependentTestFileBreaks(t *testing.T) {
	f := newFixture(t)
	f.write(
		"user/user_test.go",
		userTestSource,
	)
	f.commit("test")
	f.write(libFile, "package lib\n")
	f.write(userFile, "package user\n")

	code, out := f.runHook(libFile)

	require.NotZero(t, code, out)
}

func TestHookReportsIssuesOnChangedLinesThroughASymlinkedPath(t *testing.T) {
	requireLinter(t)
	f := newFixture(t)
	f.write(libFile, errcheckSrc)

	code, out := f.runHook(libFile)

	require.NotZero(t, code, "an unchecked error on a changed line must fail: %s", out)
	require.Contains(t, out, "errcheck")
}

func TestHookIgnoresADirectoryExcludedByBuildTags(t *testing.T) {
	requireLinter(t)
	f := newFixture(t)
	f.write(taggedFile, taggedSrc+"\n// touched\n")

	code, out := f.runHook(taggedFile)

	require.Zero(t, code, out)
}

func TestHookStillLintsOtherPackagesWhenAStagedDirectoryIsExcludedByBuildTags(t *testing.T) {
	requireLinter(t)
	f := newFixture(t)
	f.write(libFile, errcheckSrc)
	f.write(taggedFile, taggedSrc+"\n// touched\n")

	code, out := f.runHookIn(f.real, libFile, taggedFile)

	require.NotZero(t, code, "the excluded directory must not hide the issue in lib: %s", out)
	require.Contains(t, out, "errcheck")
}

func TestHookPassesOnlyBuildablePackagesToTheLinter(t *testing.T) {
	f := newFixture(t)
	argsFile := f.useFakeLinter()
	f.write(libFile, libSource+"\n// touched\n")
	f.write(taggedFile, taggedSrc+"\n// touched\n")

	code, out := f.runHook(libFile, taggedFile)

	require.Zero(t, code, out)
	args, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	require.Contains(t, string(args), "./lib\n")
	require.NotContains(
		t,
		string(args),
		"tagged",
		"a directory with no Go files for this platform must not reach the linter",
	)
}

func TestHookSkipsTheLinterWhenNoStagedPackageBuilds(t *testing.T) {
	f := newFixture(t)
	argsFile := f.useFakeLinter()
	f.write(taggedFile, taggedSrc+"\n// touched\n")

	code, out := f.runHook(taggedFile)

	require.Zero(t, code, out)
	require.NoFileExists(t, argsFile)
}

func TestHookIgnoresIssuesOnLinesThatDidNotChange(t *testing.T) {
	requireLinter(t)
	f := newFixture(t)
	f.write(libFile, errcheckSrc)
	f.commit("an old issue")
	f.write(
		libFile,
		errcheckSrc+"\n// Another is a new, correct function.\nfunc Another() int { return 2 }\n",
	)

	code, out := f.runHook(libFile)

	require.Zero(t, code, "only issues on changed lines count: %s", out)
}

func TestHookSkipsFilesOutsideTheRootModule(t *testing.T) {
	f := newFixture(t)
	f.write("nested/go.mod", "module example.com/nested\n\ngo 1.22\n")
	f.write("nested/broken.go", "package nested\n\nfunc broken( {\n")

	code, out := f.runHook("nested/broken.go")

	require.Zero(t, code, out)
}
