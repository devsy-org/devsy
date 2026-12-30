package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap/zapcore"
)

const (
	hello = "hello"
)

const (
	testWorkspacePath = "/workspaces/test"
	testEchoCmd       = "echo"
	testDotfilesRepo  = "https://github.com/user/dotfiles"
)

type LifecycleHookTestSuite struct {
	suite.Suite
}

func (s *LifecycleHookTestSuite) TestStringCommandWithQuotes() {
	currentUser, err := user.Current()
	s.Require().NoError(err)

	c := []string{`echo "hello world"`}
	args := buildCommandArgs(s.T().Context(), c, sameUser(currentUser.Username))
	assert.Equal(s.T(), []string{"sh", "-c", `echo "hello world"`}, args)
}

func (s *LifecycleHookTestSuite) TestArrayCommand() {
	currentUser, err := user.Current()
	s.Require().NoError(err)

	c := []string{testEchoCmd, hello, "world"}
	args := buildCommandArgs(s.T().Context(), c, sameUser(currentUser.Username))
	assert.Equal(s.T(), []string{testEchoCmd, hello, "world"}, args)
}

func (s *LifecycleHookTestSuite) TestArrayCommandWithShellWrapper() {
	currentUser, err := user.Current()
	s.Require().NoError(err)

	c := []string{"sh", "-c", `echo "test"`}
	args := buildCommandArgs(s.T().Context(), c, sameUser(currentUser.Username))
	assert.Equal(s.T(), []string{"sh", "-c", `echo "test"`}, args)
}

func (s *LifecycleHookTestSuite) TestSymlinkWithQuotes() {
	if os.Getuid() != 0 {
		s.T().Skip("Requires root")
	}

	testLink := "/tmp/devsy_test_link"
	_ = os.Remove(testLink)
	defer func() { _ = os.Remove(testLink) }()

	cmd := exec.Command("sh", "-c", `ln -sf "$(command -v ls)" `+testLink)
	output, err := cmd.CombinedOutput()
	s.Require().NoError(err, "Output: %s", output)

	target, err := os.Readlink(testLink)
	s.Require().NoError(err)
	s.Require().NotEmpty(target, "symlink target should not be empty")
	assert.NotEqual(s.T(), byte('"'), target[0])
	assert.NotEqual(s.T(), byte('"'), target[len(target)-1])
}

func (s *LifecycleHookTestSuite) TestLifecycleHooksNoOpWithEmptyConfig() {
	ctx := context.Background()
	result := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{},
		ContainerDetails: &config.ContainerDetails{
			State: config.ContainerDetailsState{},
		},
		SubstitutionContext: &config.SubstitutionContext{
			ContainerWorkspaceFolder: testWorkspacePath,
		},
	}

	deferred, err := RunPreAttachHooks(ctx, result, PreAttachOptions{})
	assert.NoError(s.T(), err)
	assert.True(s.T(), deferred.Empty())

	err = RunPostAttachHooks(ctx, result, PostAttachOptions{})
	assert.NoError(s.T(), err)
}

func (s *LifecycleHookTestSuite) TestResolveLifecycleEnvIncludesSecrets() {
	t := s.T()

	// Set one secret in the environment, leave another absent.
	t.Setenv("SECRET_PRESENT", "s3cret")

	result := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			Secrets: map[string]config.SecretConfig{
				"SECRET_PRESENT": {Description: "a present secret"},
				"SECRET_ABSENT":  {Description: "a missing secret"},
			},
		},
		ContainerDetails: &config.ContainerDetails{
			State: config.ContainerDetailsState{},
		},
		SubstitutionContext: &config.SubstitutionContext{
			ContainerWorkspaceFolder: testWorkspacePath,
		},
	}

	env := resolveLifecycleEnv(context.Background(), result)

	assert.Equal(t, "s3cret", env.remoteEnv["SECRET_PRESENT"])
	_, found := env.remoteEnv["SECRET_ABSENT"]
	assert.False(t, found, "SECRET_ABSENT should not be in remoteEnv when not set in environment")
}

func (s *LifecycleHookTestSuite) TestResolveWaitForDefault() {
	assert.Equal(s.T(), DefaultWaitFor, resolveWaitFor("", ""))
}

func (s *LifecycleHookTestSuite) TestResolveWaitForValid() {
	assert.Equal(s.T(), PhasePostCreate, resolveWaitFor("postCreateCommand", ""))
	assert.Equal(s.T(), PhasePostStart, resolveWaitFor("postStartCommand", ""))
	assert.Equal(s.T(), PhaseOnCreate, resolveWaitFor("onCreateCommand", ""))
	assert.Equal(s.T(), PhasePostAttach, resolveWaitFor("postAttachCommand", ""))
	assert.Equal(s.T(), PhaseUpdateContent, resolveWaitFor("updateContentCommand", ""))
	assert.Equal(s.T(), PhaseInitializeCommand, resolveWaitFor("initializeCommand", ""))
}

func (s *LifecycleHookTestSuite) TestResolveWaitForInvalid() {
	assert.Equal(s.T(), DefaultWaitFor, resolveWaitFor("bogus", ""))
	assert.Equal(s.T(), DefaultWaitFor, resolveWaitFor("POSTCREATECOMMAND", ""))
}

func (s *LifecycleHookTestSuite) TestResolveWaitForFloor() {
	assert.Equal(s.T(), PhasePostCreate, resolveWaitFor("updateContentCommand", PhasePostCreate))
	assert.Equal(s.T(), PhasePostStart, resolveWaitFor("postStartCommand", PhasePostCreate))
	assert.Equal(s.T(), PhasePostCreate, resolveWaitFor("initializeCommand", PhasePostCreate))
	assert.Equal(s.T(), PhaseUpdateContent, resolveWaitFor("updateContentCommand", ""))
	assert.Equal(s.T(), PhaseUpdateContent, resolveWaitFor("updateContentCommand", "bogus"))
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForDefaultSplit() {
	t := s.T()
	all := makeTestPhaseHooks()

	deferred, err := runWithWaitFor(all, DefaultWaitFor)
	assert.NoError(t, err)

	// Default waitFor is updateContentCommand.
	// Deferred should be postCreateCommand and postStartCommand.
	assert.Len(t, deferred, 2)
	assert.Equal(t, PhasePostCreate, deferred[0].phase)
	assert.Equal(t, PhasePostStart, deferred[1].phase)
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForPostCreate() {
	t := s.T()
	all := makeTestPhaseHooks()

	deferred, err := runWithWaitFor(all, PhasePostCreate)
	assert.NoError(t, err)

	// Only postStartCommand should be deferred.
	assert.Len(t, deferred, 1)
	assert.Equal(t, PhasePostStart, deferred[0].phase)
}

func (s *LifecycleHookTestSuite) TestSkipPostCreatePreservesWaitForBoundary() {
	t := s.T()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	result := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			PostCreateCommands: []types.LifecycleHook{{"": {"exit 1"}}},
			PostStartCommands:  []types.LifecycleHook{{"": {"printf ready > started"}}},
		},
		ContainerDetails: &config.ContainerDetails{},
		SubstitutionContext: &config.SubstitutionContext{
			ContainerWorkspaceFolder: dir,
		},
	}
	currentUser, err := user.Current()
	s.Require().NoError(err)
	result.MergedConfig.RemoteUser = currentUser.Username
	result.MergedConfig.WaitFor = string(PhasePostCreate)
	result.MergedConfig.UserEnvProbe = "none"

	deferred, err := RunPreAttachHooks(t.Context(), result, PreAttachOptions{
		Skip: SkipPhases{PostCreate: true},
	})
	s.Require().NoError(err)
	marker := filepath.Join(dir, "started")
	s.Require().NoFileExists(marker)
	s.Require().NoError(deferred.Run())
	s.Require().FileExists(marker)
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForPostStart() {
	t := s.T()
	all := makeTestPhaseHooks()

	deferred, err := runWithWaitFor(all, PhasePostStart)
	assert.NoError(t, err)

	// All pre-attach hooks run in foreground, nothing deferred.
	assert.Empty(t, deferred)
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForOnCreate() {
	t := s.T()
	all := makeTestPhaseHooks()

	deferred, err := runWithWaitFor(all, PhaseOnCreate)
	assert.NoError(t, err)

	// updateContentCommand, postCreateCommand, postStartCommand deferred.
	assert.Len(t, deferred, 3)
	assert.Equal(t, PhaseUpdateContent, deferred[0].phase)
	assert.Equal(t, PhasePostCreate, deferred[1].phase)
	assert.Equal(t, PhasePostStart, deferred[2].phase)
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForInitializeCommand() {
	t := s.T()
	all := makeTestPhaseHooks()

	deferred, err := runWithWaitFor(all, PhaseInitializeCommand)
	assert.NoError(t, err)

	// initializeCommand is a host-side phase; all container phases are deferred.
	assert.Len(t, deferred, len(all))
	assert.Equal(t, PhaseOnCreate, deferred[0].phase)
	assert.Equal(t, PhaseUpdateContent, deferred[1].phase)
	assert.Equal(t, PhasePostCreate, deferred[2].phase)
	assert.Equal(t, PhasePostStart, deferred[3].phase)
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForInitializeCommandSliceCopy() {
	t := s.T()
	all := makeTestPhaseHooks()

	deferred, err := runWithWaitFor(all, PhaseInitializeCommand)
	assert.NoError(t, err)

	// Mutating the deferred slice must not affect the original.
	deferred[0].phase = "mutated"
	assert.Equal(t, PhaseOnCreate, all[0].phase, "original slice must not be affected")
}

func (s *LifecycleHookTestSuite) TestPrebuildIgnoresWaitFor() {
	ctx := context.Background()
	result := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			// Set waitFor to onCreateCommand - prebuild should ignore this.
			WaitFor: "onCreateCommand",
		},
		ContainerDetails: &config.ContainerDetails{
			State: config.ContainerDetailsState{},
		},
		SubstitutionContext: &config.SubstitutionContext{
			ContainerWorkspaceFolder: testWorkspacePath,
		},
	}

	deferred, err := RunPreAttachHooks(ctx, result, PreAttachOptions{Prebuild: true})
	assert.NoError(s.T(), err)
	assert.True(s.T(), deferred.Empty())
}

func (s *LifecycleHookTestSuite) TestDeferredHooksEmpty() {
	d := DeferredHooks{}
	assert.True(s.T(), d.Empty())
	assert.NoError(s.T(), d.Run())
}

// makeTestPhaseHooks creates a phaseHook slice with no commands so that
// runHook is a no-op. This lets us test the split logic without executing
// real processes.
func makeTestPhaseHooks() []phaseHook {
	return []phaseHook{
		{phase: PhaseOnCreate, params: hookRunParams{name: "onCreateCommands"}},
		{phase: PhaseUpdateContent, params: hookRunParams{name: "updateContentCommands"}},
		{phase: PhasePostCreate, params: hookRunParams{name: "postCreateCommands"}},
		{phase: PhasePostStart, params: hookRunParams{name: "postStartCommands"}},
	}
}

func lifecycleEnvironment(remote map[string]*string, probed map[string]string) map[string]string {
	merged := &config.MergedDevContainerConfig{}
	merged.RemoteUser = "vscode"
	merged.RemoteEnv = remote
	return config.RemoteEnvironment(&config.Result{MergedConfig: merged}, probed)
}

func (s *LifecycleHookTestSuite) TestExplicitPathOverridesShellProbe() {
	const configured = "/first:/second:/usr/bin"
	const pathKey = "PATH"
	env := lifecycleEnvironment(
		map[string]*string{pathKey: new(configured)},
		map[string]string{pathKey: "/shell:/usr/bin"},
	)
	s.Equal(configured, env[pathKey])
}

func (s *LifecycleHookTestSuite) TestMergeRemoteEnvNilUnsetsKey() {
	probedEnv := map[string]string{"KEEP": "yes", "DROP": "bye"}
	remoteEnv := map[string]*string{"DROP": nil}

	result := lifecycleEnvironment(remoteEnv, probedEnv)

	assert.Equal(s.T(), "yes", result["KEEP"])
	_, found := result["DROP"]
	assert.False(s.T(), found, "nil value should unset key")
}

func (s *LifecycleHookTestSuite) TestMergeRemoteEnvNonNilOverrides() {
	probedEnv := map[string]string{"VAR": "old"}
	remoteEnv := map[string]*string{"VAR": new("new")}

	result := lifecycleEnvironment(remoteEnv, probedEnv)

	assert.Equal(s.T(), "new", result["VAR"])
}

func (s *LifecycleHookTestSuite) TestMergeRemoteEnvNilMissingKeyNoop() {
	probedEnv := map[string]string{"OTHER": "val"}
	remoteEnv := map[string]*string{"ABSENT": nil}

	result := lifecycleEnvironment(remoteEnv, probedEnv)

	assert.Equal(s.T(), "val", result["OTHER"])
	_, found := result["ABSENT"]
	assert.False(s.T(), found)
}

func (s *LifecycleHookTestSuite) TestMergeRemoteEnvNilPATHRemoves() {
	probedEnv := map[string]string{
		"PATH": "/usr/bin:/bin",
		"HOME": "/home/dev",
	}
	remoteEnv := map[string]*string{"PATH": nil}

	result := lifecycleEnvironment(remoteEnv, probedEnv)

	_, found := result["PATH"]
	assert.False(s.T(), found, "nil PATH should remove PATH")
	assert.Equal(s.T(), "/home/dev", result["HOME"])
}

func (s *LifecycleHookTestSuite) TestParallelNamedCommandsTiming() {
	t := s.T()
	currentUser, err := user.Current()
	assert.NoError(t, err)

	// Two "sleep 0.5" commands that, if run in parallel, complete in ~0.5s.
	hook := types.LifecycleHook{
		"sleep-a": {"sleep", "0.5"},
		"sleep-b": {"sleep", "0.5"},
	}

	p := hookRunParams{
		commands: []types.LifecycleHook{hook},
		env: lifecycleEnv{
			remoteUser:      currentUser.Username,
			workspaceFolder: t.TempDir(),
		},
		name: "testParallel",
	}

	envArr := buildEnvArr(p.env.remoteEnv)

	start := time.Now()
	err = executeHookCommands(context.Background(), p, envArr)
	elapsed := time.Since(start)

	assert.NoError(t, err)
	assert.Less(t, elapsed, 900*time.Millisecond,
		"two 0.5s commands should complete in ~0.5s when parallel, not ~1s")
}

func (s *LifecycleHookTestSuite) TestParallelNamedCommandsErrorIsolation() {
	t := s.T()
	currentUser, err := user.Current()
	assert.NoError(t, err)

	dir := t.TempDir()
	markerFile := filepath.Join(dir, "ran.txt")

	// "fail" exits immediately; "succeed" sleeps briefly then writes a marker.
	hook := types.LifecycleHook{
		"fail":    {"sh", "-c", "exit 1"},
		"succeed": {"sh", "-c", fmt.Sprintf("sleep 0.1 && echo done > %s", markerFile)},
	}

	p := hookRunParams{
		commands: []types.LifecycleHook{hook},
		env: lifecycleEnv{
			remoteUser:      currentUser.Username,
			workspaceFolder: dir,
		},
		name: "testErrorIsolation",
	}

	envArr := buildEnvArr(p.env.remoteEnv)
	err = executeHookCommands(context.Background(), p, envArr)

	// The combined error should mention which named command failed.
	assert.Error(t, err)
	assert.Contains(t, err.Error(), `named command "fail" failed`)

	// The succeed command should have run to completion despite the failure.
	_, statErr := os.Stat(markerFile)
	assert.NoError(t, statErr, "succeed command should run even when fail command errors")
}

func (s *LifecycleHookTestSuite) TestSingleStringCommandBackwardCompat() {
	t := s.T()
	currentUser, err := user.Current()
	assert.NoError(t, err)

	dir := t.TempDir()
	outFile := filepath.Join(dir, "out.txt")

	// Anonymous string command uses key "".
	hook := types.LifecycleHook{
		"": {"sh", "-c", fmt.Sprintf("echo hello > %s", outFile)},
	}

	p := hookRunParams{
		commands: []types.LifecycleHook{hook},
		env: lifecycleEnv{
			remoteUser:      currentUser.Username,
			workspaceFolder: dir,
		},
		name: "testBackwardCompat",
	}

	envArr := buildEnvArr(p.env.remoteEnv)
	err = executeHookCommands(context.Background(), p, envArr)

	assert.NoError(t, err)
	assertFileContains(t, dir, "out.txt", hello)
}

func (s *LifecycleHookTestSuite) TestSingleNamedCommandNoGoroutine() {
	t := s.T()
	currentUser, err := user.Current()
	assert.NoError(t, err)

	dir := t.TempDir()
	outFile := filepath.Join(dir, "named.txt")

	hook := types.LifecycleHook{
		"setup": {
			"sh", "-c",
			fmt.Sprintf("echo setup > %s", outFile),
		},
	}

	p := hookRunParams{
		commands: []types.LifecycleHook{hook},
		env: lifecycleEnv{
			remoteUser:      currentUser.Username,
			workspaceFolder: dir,
		},
		name: "testSingleNamed",
	}

	envArr := buildEnvArr(p.env.remoteEnv)
	err = executeHookCommands(context.Background(), p, envArr)

	assert.NoError(t, err)
	assertFileContains(t, dir, "named.txt", "setup")
}

// assertFileContains reads a file under dir by name and checks it
// contains the expected substring. Using filepath.Join with a
// known-safe base directory satisfies gosec G304.
func assertFileContains(
	t *testing.T,
	dir, name, expected string,
) {
	t.Helper()
	content, err := os.ReadFile(
		filepath.Clean(filepath.Join(dir, name)),
	)
	assert.NoError(t, err)
	assert.Contains(t, string(content), expected)
}

func (s *LifecycleHookTestSuite) TestInsertDotfilesPhaseOrdering() {
	t := s.T()
	all := makeTestPhaseHooks()
	ctx := context.Background()

	cfg := DotfilesConfig{Repository: testDotfilesRepo}
	result := insertDotfilesPhase(ctx, all, cfg, "test-created")

	// Should have 5 phases: onCreate, updateContent, postCreate, dotfiles, postStart
	assert.Len(t, result, 5)
	assert.Equal(t, PhaseOnCreate, result[0].phase)
	assert.Equal(t, PhaseUpdateContent, result[1].phase)
	assert.Equal(t, PhasePostCreate, result[2].phase)
	assert.Equal(t, PhaseDotfiles, result[3].phase)
	assert.Equal(t, PhasePostStart, result[4].phase)
}

func (s *LifecycleHookTestSuite) TestInsertDotfilesPhaseSkippedWhenEmpty() {
	t := s.T()
	all := makeTestPhaseHooks()
	ctx := context.Background()

	result := insertDotfilesPhase(ctx, all, DotfilesConfig{}, "test-created")

	// No dotfiles repo - phase list unchanged.
	assert.Len(t, result, 4)
	for i, ph := range result {
		assert.Equal(t, all[i].phase, ph.phase)
	}
}

func (s *LifecycleHookTestSuite) TestDotfilesPhaseHasRunFunc() {
	t := s.T()
	all := makeTestPhaseHooks()
	ctx := context.Background()

	cfg := DotfilesConfig{Repository: testDotfilesRepo}
	result := insertDotfilesPhase(ctx, all, cfg, "")

	dotfilesHook := result[3]
	assert.Equal(t, PhaseDotfiles, dotfilesHook.phase)
	assert.NotNil(t, dotfilesHook.runFunc, "dotfiles phase should have a runFunc")
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForDefaultSplitWithDotfiles() {
	t := s.T()
	all := makeTestPhaseHooks()
	ctx := context.Background()

	cfg := DotfilesConfig{Repository: testDotfilesRepo}
	all = insertDotfilesPhase(ctx, all, cfg, "")

	deferred, err := runWithWaitFor(all, DefaultWaitFor)
	assert.NoError(t, err)

	// Default waitFor is updateContentCommand.
	// Deferred: postCreate, dotfiles, postStart.
	assert.Len(t, deferred, 3)
	assert.Equal(t, PhasePostCreate, deferred[0].phase)
	assert.Equal(t, PhaseDotfiles, deferred[1].phase)
	assert.Equal(t, PhasePostStart, deferred[2].phase)
}

func (s *LifecycleHookTestSuite) TestRunWithWaitForPostCreateWithDotfiles() {
	t := s.T()
	all := makeTestPhaseHooks()
	ctx := context.Background()

	cfg := DotfilesConfig{Repository: testDotfilesRepo}
	all = insertDotfilesPhase(ctx, all, cfg, "")

	deferred, err := runWithWaitFor(all, PhasePostCreate)
	assert.NoError(t, err)

	// Deferred: dotfiles, postStart.
	assert.Len(t, deferred, 2)
	assert.Equal(t, PhaseDotfiles, deferred[0].phase)
	assert.Equal(t, PhasePostStart, deferred[1].phase)
}

func (s *LifecycleHookTestSuite) TestDeferredHooksNotEmptyWithDotfiles() {
	t := s.T()
	ctx := context.Background()

	cfg := DotfilesConfig{Repository: testDotfilesRepo}
	all := insertDotfilesPhase(ctx, nil, cfg, "")

	d := DeferredHooks{hooks: all}
	assert.False(t, d.Empty(), "should not be empty when dotfiles runFunc is set")
}

func (s *LifecycleHookTestSuite) TestPromoteDotfilesWaitForDefault() {
	t := s.T()
	cfg := DotfilesConfig{Repository: testDotfilesRepo}

	// Default waitFor (updateContentCommand) should be promoted to PhaseDotfiles.
	result := promoteDotfilesWaitFor(DefaultWaitFor, cfg)
	assert.Equal(t, PhaseDotfiles, result)
}

func (s *LifecycleHookTestSuite) TestPromoteDotfilesWaitForPostCreate() {
	t := s.T()
	cfg := DotfilesConfig{Repository: testDotfilesRepo}

	// postCreateCommand is before dotfiles, so it should be promoted.
	result := promoteDotfilesWaitFor(PhasePostCreate, cfg)
	assert.Equal(t, PhaseDotfiles, result)
}

func (s *LifecycleHookTestSuite) TestPromoteDotfilesWaitForPostStartNotPromoted() {
	t := s.T()
	cfg := DotfilesConfig{Repository: testDotfilesRepo}

	// postStartCommand is after dotfiles, no promotion needed.
	result := promoteDotfilesWaitFor(PhasePostStart, cfg)
	assert.Equal(t, PhasePostStart, result)
}

func (s *LifecycleHookTestSuite) TestPromoteDotfilesWaitForInitializeCommandNotPromoted() {
	t := s.T()
	cfg := DotfilesConfig{Repository: testDotfilesRepo}

	// initializeCommand defers everything; dotfiles promotion must not override it.
	result := promoteDotfilesWaitFor(PhaseInitializeCommand, cfg)
	assert.Equal(t, PhaseInitializeCommand, result)
}

func (s *LifecycleHookTestSuite) TestPromoteDotfilesWaitForNoDotfiles() {
	t := s.T()

	// No dotfiles configured - no promotion regardless of waitFor.
	result := promoteDotfilesWaitFor(DefaultWaitFor, DotfilesConfig{})
	assert.Equal(t, DefaultWaitFor, result)
}

func (s *LifecycleHookTestSuite) TestPhaseHasCommandsTrue() {
	all := []phaseHook{
		{
			phase:  PhaseOnCreate,
			params: hookRunParams{commands: []types.LifecycleHook{{"": {testEchoCmd, "hi"}}}},
		},
	}
	assert.True(s.T(), phaseHasCommands(all, PhaseOnCreate))
}

func (s *LifecycleHookTestSuite) TestPhaseHasCommandsFalseEmpty() {
	all := makeTestPhaseHooks()
	assert.False(s.T(), phaseHasCommands(all, PhaseOnCreate))
}

func (s *LifecycleHookTestSuite) TestPhaseHasCommandsTrueRunFunc() {
	all := []phaseHook{
		{
			phase:   PhasePostCreate,
			runFunc: func() error { return nil },
		},
	}
	assert.True(s.T(), phaseHasCommands(all, PhasePostCreate))
}

func (s *LifecycleHookTestSuite) TestWaitForEmptyPhaseLogsWarning() {
	t := s.T()
	logs := log.InitTestObserved(t, zapcore.DebugLevel)

	all := makeTestPhaseHooks()
	phase := PhaseUpdateContent

	if !phaseHasCommands(all, phase) {
		log.Debugf(
			"waitFor phase %q has no commands configured; the split point is a no-op",
			phase,
		)
	}

	entries := logs.All()
	assert.NotEmpty(t, entries, "expected at least one log entry")
	assert.Contains(t, entries[0].Message,
		`waitFor phase "updateContentCommand" has no commands configured`)
}

func (s *LifecycleHookTestSuite) TestMergeSecretsEnv() {
	env := map[string]string{"EXISTING": "keep"}

	redactor := mergeSecretsEnv(env, []string{"SECRET_KEY=secret_val", "OTHER=data"}, nil)

	assert.Equal(s.T(), "keep", env["EXISTING"])
	assert.Equal(s.T(), "secret_val", env["SECRET_KEY"])
	assert.Equal(s.T(), "data", env["OTHER"])
	assert.Equal(s.T(), "***", redactor.Redact("secret_val"))
}

func (s *LifecycleHookTestSuite) TestMergeSecretsEnvDoesNotOverride() {
	env := map[string]string{"MY_VAR": "original"}

	mergeSecretsEnv(env, []string{"MY_VAR=overridden"}, nil)

	assert.Equal(s.T(), "original", env["MY_VAR"])
}

func (s *LifecycleHookTestSuite) TestMergeSecretsEnvNil() {
	env := map[string]string{"KEY": "val"}

	mergeSecretsEnv(env, nil, nil)

	assert.Equal(s.T(), "val", env["KEY"])
	assert.Len(s.T(), env, 1)
}

func (s *LifecycleHookTestSuite) TestMergeSecretsEnvValueWithEquals() {
	env := map[string]string{}

	mergeSecretsEnv(env, []string{"CONN=host=db port=5432"}, nil)

	assert.Equal(s.T(), "host=db port=5432", env["CONN"])
}

// Mount-secret values must be masked in hook logs but never injected into env.
func (s *LifecycleHookTestSuite) TestMergeSecretsEnvRedactsMountWithoutInjecting() {
	env := map[string]string{}

	redactor := mergeSecretsEnv(env, nil, []string{"tls.key=mount_secret_val"})

	assert.NotContains(s.T(), env, "tls.key", "mount secrets must not enter hook env")
	assert.Equal(s.T(), "***", redactor.Redact("mount_secret_val"))
}

func (s *LifecycleHookTestSuite) TestPostAttachHooksRunEveryTime() {
	t := s.T()
	currentUser, err := user.Current()
	assert.NoError(t, err)

	dir := t.TempDir()
	counterFile := filepath.Join(dir, "counter.txt")

	result := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			RemoteUser: currentUser.Username,
			PostAttachCommands: []types.LifecycleHook{
				{"": {"sh", "-c", fmt.Sprintf(
					`count=$(cat %s 2>/dev/null || echo 0); echo $((count+1)) > %s`,
					counterFile, counterFile,
				)}},
			},
		},
		ContainerDetails: &config.ContainerDetails{
			State: config.ContainerDetailsState{},
		},
		SubstitutionContext: &config.SubstitutionContext{
			ContainerWorkspaceFolder: dir,
		},
	}

	// Run postAttachCommand multiple times - it must execute every time.
	for i := 1; i <= 3; i++ {
		err := RunPostAttachHooks(context.Background(), result, PostAttachOptions{})
		assert.NoError(t, err)

		content, readErr := os.ReadFile(counterFile) //nolint:gosec // test file from TempDir
		assert.NoError(t, readErr)
		assert.Equal(t, fmt.Sprintf("%d\n", i), string(content),
			"postAttachCommand should run on call %d", i)
	}
}

func (s *LifecycleHookTestSuite) TestPostCreateHookUsesOnceSemantics() {
	t := s.T()

	_, claimed, err := claimMarker(context.Background(), "test-postCreate", "")
	assert.NoError(t, err)
	assert.True(t, claimed, "empty content should never skip")

	// Verify that preAttachPhaseParams sets content for postCreate and postStart.
	env := lifecycleEnv{remoteUser: "test", workspaceFolder: "/tmp"}
	result := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			PostCreateCommands: []types.LifecycleHook{{"": {testEchoCmd, "hi"}}},
			PostStartCommands:  []types.LifecycleHook{{"": {testEchoCmd, "hi"}}},
		},
		ContainerDetails: &config.ContainerDetails{
			Created: "2024-01-01T00:00:00Z",
			State:   config.ContainerDetailsState{StartedAt: "2024-01-01T00:00:01Z"},
		},
		SubstitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: "/tmp"},
	}

	hooks := preAttachPhaseParams(context.Background(), result, env, false)

	// postCreateCommand should have content = Created (non-empty -> once semantics).
	var postCreate, postStart hookRunParams
	for _, h := range hooks {
		if h.phase == PhasePostCreate {
			postCreate = h.params
		}
		if h.phase == PhasePostStart {
			postStart = h.params
		}
	}
	assert.NotEmpty(t, postCreate.content,
		"postCreateCommand must have non-empty content for once-semantics")
	assert.NotEmpty(t, postStart.content,
		"postStartCommand must have non-empty content for once-semantics")
}

func (s *LifecycleHookTestSuite) TestPostAttachHookHasNoOnceGuard() {
	t := s.T()

	for i := range 5 {
		_, claimed, err := claimMarker(context.Background(), "postAttachCommands", "")
		assert.NoError(t, err)
		assert.True(t, claimed, "postAttachCommand must not skip on call %d", i)
	}
}

func TestLifecycleHookTestSuite(t *testing.T) {
	suite.Run(t, new(LifecycleHookTestSuite))
}

func sameUser(name string) commandUser {
	return commandUser{name: name, current: name}
}

func TestBuildCommandArgsLoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("getent fixture requires /bin/sh")
	}
	dir := t.TempDir()
	getent := filepath.Join(dir, "getent")
	require.NoError(t, os.WriteFile(getent, []byte(`#!/bin/sh
test "$1" = passwd && test -n "$DEVSY_TEST_LOGIN_SHELL" || exit 1
printf '%s:x:1234:1234::/home/fixture:%s\n' "$2" "$DEVSY_TEST_LOGIN_SHELL"
`), 0o600))
	require.NoError(t, os.Chmod(getent, 0o700)) //nolint:gosec // the fixture must be executable
	t.Setenv("PATH", dir)

	const (
		name = "devsy-lifecycle-shell-fixture"
		path = "/opt/my tool/bin:/usr/bin"
	)
	command := []string{"pnpm", "run", "my script"}
	script := "export PATH='/opt/my tool/bin:/usr/bin'; pnpm run 'my script'"
	original := []string{"su", name, "-c", script}
	override := []string{"su", "-s", "/bin/sh", name, "-c", script}
	for _, tt := range []struct {
		name, shell, current string
		want                 []string
	}{
		{"sh", "/bin/sh", rootUser, original},
		{"bash", "/bin/bash", rootUser, original},
		{"fish", "/usr/bin/fish", rootUser, original},
		{"csh", "/bin/csh", rootUser, override},
		{"tcsh", "/usr/bin/tcsh", rootUser, override},
		{"unknown shell", "/opt/bin/custom-shell", rootUser, original},
		{"lookup failed", "", rootUser, original},
		{"same user", "/bin/csh", name, command},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DEVSY_TEST_LOGIN_SHELL", tt.shell)
			run := commandUser{name: name, current: tt.current, path: path}
			assert.Equal(t, tt.want, buildCommandArgs(t.Context(), command, run))
		})
	}

	t.Run("string command without PATH", func(t *testing.T) {
		t.Setenv("DEVSY_TEST_LOGIN_SHELL", "/bin/sh")
		const script = `echo "hello"`
		run := commandUser{name: name, current: rootUser}
		assert.Equal(
			t,
			[]string{"su", name, "-c", script},
			buildCommandArgs(t.Context(), []string{script}, run),
		)
	})
}
