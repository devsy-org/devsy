package main

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWSLgBuild(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test binaries")
	runner := &e2eFakeRunner{}
	tests := wslgTests{dir: dir, runner: runner, out: io.Discard, errOut: io.Discard}

	require.NoError(t, tests.build(t.Context()))
	require.DirExists(t, dir)
	require.Equal(t, []commandSpec{
		{Name: "go", Args: []string{"mod", "download"}, Stdout: io.Discard, Stderr: io.Discard},
		{
			Name:   cmdGo,
			Args:   []string{unitGoTest, "-c", "-o", dir, "./internal/wslg", "./internal/compose"},
			Stdout: io.Discard,
			Stderr: io.Discard,
		},
	}, runner.specs)
}

func TestWSLgTestRunsBothBinariesEvenAfterFailure(t *testing.T) {
	dir := t.TempDir()
	suffix := ".test"
	if runtime.GOOS == osWindows {
		suffix = ".test.exe"
	}
	wslgBinary := filepath.Join(dir, "wslg"+suffix)
	composeBinary := filepath.Join(dir, "compose"+suffix)
	testErr := errors.New("WSLg failed")
	runner := &e2eFakeRunner{errs: map[string]error{wslgBinary: testErr}}
	tests := wslgTests{dir: dir, runner: runner, out: io.Discard, errOut: io.Discard}

	require.ErrorIs(t, tests.test(t.Context()), testErr)
	require.Equal(t, []commandSpec{
		{
			Name:   dockerBinary,
			Args:   []string{focusedCompose, focusedVersion},
			Stdout: io.Discard,
			Stderr: io.Discard,
		},
		{
			Name: wslgBinary,
			Dir:  filepath.FromSlash("internal/wslg"),
			Args: []string{
				"-test.count=1",
				focusedTestV,
				"-test.timeout=3m",
				"-test.run=^TestWSLg",
				"-test.paniconexit0",
			},
			Stdout: io.Discard,
			Stderr: io.Discard,
		},
		{
			Name: composeBinary,
			Dir:  filepath.FromSlash("internal/compose"),
			Args: []string{
				"-test.count=1",
				focusedTestV,
				"-test.timeout=3m",
				"-test.run=^TestWSLg",
				"-test.paniconexit0",
			},
			Stdout: io.Discard,
			Stderr: io.Discard,
		},
	}, runner.specs)
}

func TestWSLgRequiredCommandsFailFast(t *testing.T) {
	failure := errors.New("command failed")
	runner := &e2eFakeRunner{errs: map[string]error{"go": failure, "docker": failure}}
	tests := wslgTests{dir: t.TempDir(), runner: runner}

	require.ErrorIs(t, tests.build(t.Context()), failure)
	require.ErrorIs(t, tests.test(t.Context()), failure)
	require.Equal(t, []string{"go", "docker"}, runner.names())
}

func TestWSLgCLIRejectsMissingBuildDirectory(t *testing.T) {
	t.Setenv("RUNNER_TEMP", "")
	var stderr bytes.Buffer

	require.Equal(t, 2, runCLI([]string{"wslg", wslgTestMode}, io.Discard, &stderr))
	require.Contains(t, stderr.String(), "RUNNER_TEMP must be an absolute path")
}
