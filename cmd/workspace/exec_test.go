package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	flagSkipPostCreate  = names.Flag(names.SkipPostCreate)
	flagWorkspaceFolder = names.Flag(names.WorkspaceFolder)
)

const (
	testTmpDir   = "/tmp"
	testCmdEcho  = "echo"
	testCmdHello = "hello"
)

func TestValidateRemoteEnv_Valid(t *testing.T) {
	cmd := &ExecCmd{
		GlobalFlags: &flags.GlobalFlags{},
		RemoteEnv:   []string{"FOO=bar", "BAZ=qux=extra"},
	}
	assert.NoError(t, cmd.validateRemoteEnv())
}

func TestValidateRemoteEnv_Empty(t *testing.T) {
	cmd := &ExecCmd{
		GlobalFlags: &flags.GlobalFlags{},
		RemoteEnv:   []string{},
	}
	assert.NoError(t, cmd.validateRemoteEnv())
}

func TestValidateRemoteEnv_MissingEquals(t *testing.T) {
	cmd := &ExecCmd{
		GlobalFlags: &flags.GlobalFlags{},
		RemoteEnv:   []string{"INVALID"},
	}
	err := cmd.validateRemoteEnv()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be KEY=VALUE format")
}

func TestValidateRemoteEnv_EmptyKey(t *testing.T) {
	cmd := &ExecCmd{
		GlobalFlags: &flags.GlobalFlags{},
		RemoteEnv:   []string{"=value"},
	}
	err := cmd.validateRemoteEnv()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be KEY=VALUE format")
}

func TestNewExecCmd_DefaultsToCwdWhenNoTarget(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	execCmd.SetArgs([]string{"--", testCmdEcho, testCmdHello})
	err := execCmd.Execute()
	// No target now defaults to cwd instead of erroring; assert the old hard error is gone.
	if err != nil {
		assert.NotContains(
			t, err.Error(),
			"either --workspace-folder or --container-id must be provided",
		)
	}
}

func TestNewExecCmd_RequiresArgs(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	execCmd.SetArgs([]string{flagWorkspaceFolder, testTmpDir + "/test"})
	err := execCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires at least 1 arg")
}

func TestNewExecCmd_RejectsMultipleNames(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	execCmd.SetArgs([]string{"ws-one", "ws-two", "--", testCmdEcho, testCmdHello})
	err := execCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most one workspace name")
}

func TestNewExecCmd_RequiresCommandAfterDash(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	execCmd.SetArgs([]string{"my-ws", "--"})
	err := execCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a command to execute is required after --")
}

func TestResolveDockerCommand_NilWorkspace(t *testing.T) {
	result := workspace2.ResolveDockerCommand(nil, "")
	assert.Equal(t, "docker", result)
}

func TestResolveDockerCommand_OverrideBeatsDefault(t *testing.T) {
	result := workspace2.ResolveDockerCommand(nil, "/usr/local/bin/podman")
	assert.Equal(t, "/usr/local/bin/podman", result, "explicit override must win over the default")
}

func TestExecCmd_DockerPathFlag(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	flag := execCmd.Flags().Lookup(names.DockerPath)
	require.NotNil(t, flag)
	assert.Equal(t, "", flag.DefValue)
}

func TestExecCmd_ContainerIDTakesPrecedenceOverWorkspaceFolder(t *testing.T) {
	cmd := &ExecCmd{
		GlobalFlags:     &flags.GlobalFlags{ResultFormat: "auto"},
		WorkspaceFolder: "/some/folder",
		ContainerID:     "nonexistent-container-id-12345",
	}
	// With both set, Run must take the container-id branch: the error references the
	// container id, proving it did not try to resolve the folder via workspace.Get.
	err := cmd.Run(t.Context(), []string{testCmdEcho, testCmdHello})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nonexistent-container-id-12345")
}

func TestExecCmd_NonExistentContainerID(t *testing.T) {
	cmd := &ExecCmd{
		GlobalFlags: &flags.GlobalFlags{},
		ContainerID: "nonexistent-container-id-12345",
	}
	err := cmd.runWithContainerID(t.Context(), []string{testCmdEcho, testCmdHello})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nonexistent-container-id-12345")
}

func TestExecCmd_ContainerDataFolderFlag(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	flag := execCmd.Flags().Lookup(names.ContainerDataFolder)
	require.NotNil(t, flag)
	assert.Equal(t, "", flag.DefValue)
}

func TestExecCmd_ContainerDataFolderFlagParsesValue(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	err := execCmd.ParseFlags([]string{
		flagWorkspaceFolder, testTmpDir,
		names.Flag(names.ContainerDataFolder), "/custom/data",
	})
	require.NoError(t, err)

	flag := execCmd.Flags().Lookup(names.ContainerDataFolder)
	assert.Equal(t, "/custom/data", flag.Value.String())
}

func TestExecCmd_SkipPostCreateFlag(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	flag := execCmd.Flags().Lookup(names.SkipPostCreate)
	require.NotNil(t, flag)
	assert.Equal(t, "false", flag.DefValue)
}

func TestExecCmd_SkipPostCreateFlagParsesValue(t *testing.T) {
	execCmd := NewExecCmd(&flags.GlobalFlags{})
	err := execCmd.ParseFlags([]string{
		flagWorkspaceFolder, testTmpDir,
		flagSkipPostCreate,
	})
	require.NoError(t, err)

	val, err := execCmd.Flags().GetBool(names.SkipPostCreate)
	require.NoError(t, err)
	assert.True(t, val)
}

func TestExecCmd_ParsesPositionalName(t *testing.T) {
	var gotName string
	var gotCmdArgs []string

	execCmd := NewExecCmd(&flags.GlobalFlags{})
	// Production RunE calls cmd.Run, which reaches Docker, so it can't run in a
	// unit test. We mirror the ArgsLenAtDash split here to lock in the contract;
	// the resolution behavior itself is covered by TestResolveExecTarget.
	execCmd.RunE = func(cobraCmd *cobra.Command, args []string) error {
		dash := cobraCmd.ArgsLenAtDash()
		if dash >= 0 {
			if dash == 1 {
				gotName = args[0]
			}
			gotCmdArgs = args[dash:]
		} else {
			gotCmdArgs = args
		}
		return nil
	}
	execCmd.SetArgs([]string{"my-ws", "--", testCmdEcho, testCmdHello})

	require.NoError(t, execCmd.Execute())
	assert.Equal(t, "my-ws", gotName)
	assert.Equal(t, []string{testCmdEcho, testCmdHello}, gotCmdArgs)
}

func TestResolveExecTarget(t *testing.T) {
	const cwd = "/current/dir"
	const testWsName = "my-ws"
	const testFolder = "/some/path"

	cases := []struct {
		name    string
		cmd     *ExecCmd
		want    []string
		wantErr string
	}{
		{
			name: "name only",
			cmd:  &ExecCmd{GlobalFlags: &flags.GlobalFlags{}, WorkspaceName: testWsName},
			want: []string{testWsName},
		},
		{
			name: "folder only",
			cmd:  &ExecCmd{GlobalFlags: &flags.GlobalFlags{}, WorkspaceFolder: testFolder},
			want: []string{testFolder},
		},
		{
			name: "cwd default when nothing specified",
			cmd:  &ExecCmd{GlobalFlags: &flags.GlobalFlags{}},
			want: []string{cwd},
		},
		{
			name: "name and folder conflict",
			cmd: &ExecCmd{
				GlobalFlags:     &flags.GlobalFlags{},
				WorkspaceName:   testWsName,
				WorkspaceFolder: testFolder,
			},
			wantErr: "not both",
		},
		{
			name: "name and container-id conflict",
			cmd: &ExecCmd{
				GlobalFlags:   &flags.GlobalFlags{},
				WorkspaceName: testWsName,
				ContainerID:   "abc123",
			},
			wantErr: "not both",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveExecTarget(tc.cmd, cwd)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
