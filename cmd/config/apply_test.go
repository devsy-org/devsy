package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	workspacecmd "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/types"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testContainerName = "my-container"
	testWorkspacePath = "/workspaces/project"
	testEnvFlag       = "-e"
	testEnvBaz        = "BAZ=qux"
	testEnvFoo        = "FOO=bar"
	testWorkdirFlag   = "--workdir"
	testCmdEcho       = "echo"
	testCmdHello      = "hello"
)

func TestNewApplyCmd_CommandName(t *testing.T) {
	cmd := NewApplyCmd(&flags.GlobalFlags{})
	assert.Equal(t, "apply", cmd.Use)
}

func TestNewApplyCmd_ContainerFlagRequired(t *testing.T) {
	cmd := NewApplyCmd(&flags.GlobalFlags{})
	f := cmd.Flags().Lookup(names.Container)
	require.NotNil(t, f)

	annotations := cmd.MarkFlagRequired(names.Container)
	assert.NoError(t, annotations)
}

func TestNewApplyCmd_ConfigFlagOptional(t *testing.T) {
	cmd := NewApplyCmd(&flags.GlobalFlags{})
	f := cmd.Flags().Lookup(names.Config)
	require.NotNil(t, f)
	assert.Equal(t, "", f.DefValue)
}

func TestNewApplyCmd_WorkspaceFolderFlagOptional(t *testing.T) {
	cmd := NewApplyCmd(&flags.GlobalFlags{})
	f := cmd.Flags().Lookup(names.WorkspaceFolder)
	require.NotNil(t, f)
	assert.Equal(t, "", f.DefValue)
}

func TestNewApplyCmd_DockerPathFlagOptional(t *testing.T) {
	cmd := NewApplyCmd(&flags.GlobalFlags{})
	f := cmd.Flags().Lookup(names.DockerPath)
	require.NotNil(t, f)
	assert.Equal(t, "", f.DefValue)
}

func TestNewApplyCmd_FailsWithoutContainer(t *testing.T) {
	cmd := NewApplyCmd(&flags.GlobalFlags{})
	cmd.SetArgs([]string{})
	err := cmd.Execute()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "required flag")
}

func TestBuildContainerEnvArgs(t *testing.T) {
	env := map[string]string{
		"FOO": "bar",
		"BAZ": "qux",
	}
	args := buildContainerEnvArgs(env, nil)
	expected := []string{testEnvFlag, testEnvBaz, testEnvFlag, testEnvFoo}
	assert.Equal(t, expected, args)
}

func TestBuildContainerEnvArgs_Empty(t *testing.T) {
	args := buildContainerEnvArgs(nil, nil)
	assert.Nil(t, args)
}

func TestApplyCmd_ResolveDockerPath_Default(t *testing.T) {
	cmd := &ApplyCmd{GlobalFlags: &flags.GlobalFlags{}}
	assert.Equal(t, workspace.DefaultDockerCommand, cmd.resolveDockerPath())
}

func TestApplyCmd_ResolveDockerPath_Custom(t *testing.T) {
	cmd := &ApplyCmd{
		GlobalFlags: &flags.GlobalFlags{},
		DockerPath:  "/usr/local/bin/podman",
	}
	assert.Equal(t, "/usr/local/bin/podman", cmd.resolveDockerPath())
}

func TestApplyLifecycleJoinsNamedCommandsBeforeContinuing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile(workspacecmd.DockerExecSubcommand,
		[]byte("shift; exec \"$@\"\n"), 0o600))
	params := &workspacecmd.LifecycleExecParams{
		Ctx: t.Context(), Helper: &docker.DockerHelper{DockerCommand: "sh"},
		ContainerID: testContainerName,
	}
	const rendezvous = `
: > "$1-ready"
retries=100
until [ -f "$2-ready" ]; do
    test "$retries" -gt 0 || exit 90
    retries=$((retries - 1))
    sleep 0.02
done
: > "$1-finished"
`
	const left, right = "left", "right"
	result := &devcconfig.Result{MergedConfig: &devcconfig.MergedDevContainerConfig{
		OnCreateCommands: []types.LifecycleHook{
			{
				left:  {"sh", "-ec", rendezvous, "sh", left, right},
				right: {"sh", "-ec", rendezvous, "sh", right, left},
			},
			{"": {"test -f left-finished && test -f right-finished && touch joined"}},
		},
		PostCreateCommands: []types.LifecycleHook{
			{"": {"test -f joined && touch phase-finished"}},
		},
	}}

	require.NoError(t, (&ApplyCmd{}).runApplyLifecycleHooks(params, result))
	assert.FileExists(t, "phase-finished")
}

func TestApplyStatusReporterEmitsCurrentStatusEnvelope(t *testing.T) {
	var out bytes.Buffer
	reporter, err := newStatusReporter("json", &out, false, false)
	require.NoError(t, err)
	reporter.Report(status.Event{
		Phase: status.PhaseReady,
		State: status.StateSucceeded,
	})

	var envelope map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &envelope))
	assert.Equal(t, "status", envelope["kind"])
	assert.Equal(t, float64(1), envelope["schemaVersion"])
	assert.Equal(t, string(status.PipelineWorkspaceUp), envelope["pipeline"])
	assert.Equal(t, string(status.StateSucceeded), envelope["state"])
}

func TestStatusReporterNoStatus(t *testing.T) {
	for _, format := range []string{"plain", "json"} {
		t.Run(format, func(t *testing.T) {
			var out bytes.Buffer
			reporter, err := newStatusReporter(format, &out, false, true)
			require.NoError(t, err)
			reporter.Report(status.Event{Phase: status.PhaseReady, State: status.StateSucceeded})
			require.Empty(t, out.String())
		})
	}
}

func TestStageFeaturesDoesNotWriteThroughSymlinks(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "feature")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	outside := map[string]string{
		"devcontainer-features.env":        filepath.Join(root, "outside-env"),
		"devcontainer-features-install.sh": filepath.Join(root, "outside-wrapper"),
	}
	for name, target := range outside {
		require.NoError(t, os.WriteFile(target, []byte("outside"), 0o600))
		if err := os.Symlink(target, filepath.Join(folder, name)); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
	}

	stageDir := filepath.Join(root, "stage")
	require.NoError(t, os.MkdirAll(stageDir, 0o750))
	cmd := &ApplyCmd{}
	err := cmd.stageFeatures([]*devcconfig.FeatureSet{{
		ConfigID: "test",
		Folder:   folder,
		Config:   &devcconfig.FeatureConfig{},
	}}, stageDir, "root")
	require.NoError(t, err)

	for name, target := range outside {
		data, err := os.ReadFile(filepath.Clean(target))
		require.NoError(t, err)
		assert.Equal(t, "outside", string(data), "%s target was modified", name)
		info, err := os.Lstat(filepath.Join(stageDir, "0", name))
		require.NoError(t, err)
		assert.True(t, info.Mode().IsRegular(), "%s must be a regular file", name)
	}
}
