package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	devsy = "devsy"
)

func TestExitCodeForError_WorkspaceNotFound(t *testing.T) {
	err := fmt.Errorf("get workspace: %w", workspace.ErrWorkspaceNotFound)
	assert.Equal(t, exitcode.Retryable, cliruntime.ExitCodeForError(err, true))
}

func TestExitCodeForError_GenericFailure(t *testing.T) {
	assert.Equal(t, exitcode.Failure, cliruntime.ExitCodeForError(fmt.Errorf("boom"), true))
}

func TestRenderCLIErrorRedactsEnvironmentSecrets(t *testing.T) {
	t.Setenv("DEVSY_ROOT_ERROR_SECRET", "root-error-secret-846302")
	r, w, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = w
	cliruntime.RenderCLIError(&clierr.CLIError{
		Code:    clierr.CodeUnknown,
		Message: "failed with root-error-secret-846302",
		Hint:    "remove root-error-secret-846302 and retry",
		Context: map[string]string{ //nolint:gosec // test credential fixture
			"token": "root-error-secret-846302",
		},
	}, false)
	require.NoError(t, w.Close())
	os.Stderr = original
	data, readErr := io.ReadAll(r)
	require.NoError(t, readErr)
	output := string(data)
	assert.NotContains(t, output, "root-error-secret-846302")
	assert.Contains(t, output, "***")
}

func TestRenderCLIErrorMachineModeWritesDirectEnvelope(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = w
	cliruntime.RenderCLIError(
		&clierr.CLIError{Code: clierr.CodeUnknown, Message: "machine failure"},
		true,
	)
	require.NoError(t, w.Close())
	os.Stderr = original
	var envelope struct {
		Kind    string `json:"kind"`
		Outcome string `json:"outcome"`
		Message string `json:"message"`
	}
	require.NoError(t, json.NewDecoder(r).Decode(&envelope))
	assert.Equal(t, "error", envelope.Kind)
	assert.Equal(t, "error", envelope.Outcome)
	assert.Equal(t, "machine failure", envelope.Message)
}

func TestRenderCLIErrorMachineModeIgnoresDiagnosticLevel(t *testing.T) {
	for _, level := range log.ValidLevels() {
		t.Run(level, func(t *testing.T) {
			log.Init(log.Config{Level: level})
			r, w, err := os.Pipe()
			require.NoError(t, err)
			original := os.Stderr
			os.Stderr = w
			cliruntime.RenderCLIError(
				&clierr.CLIError{Code: clierr.CodeUnknown, Message: "machine failure"},
				true,
			)
			require.NoError(t, w.Close())
			os.Stderr = original

			var envelope devcconfig.ErrorEnvelope
			require.NoError(t, json.NewDecoder(r).Decode(&envelope))
			assert.Equal(t, "error", envelope.Kind)
			assert.Equal(t, "error", envelope.Outcome)
			assert.Equal(t, "machine failure", envelope.Message)
		})
	}
}

func TestTopLevelCommand(t *testing.T) {
	rootCmd, _ := BuildRoot()

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			"daemon stays in sandbox",
			[]string{cliruntime.InternalCommand, "daemon-local"},
			cliruntime.InternalCommand,
		},
		{
			"nested internal command",
			[]string{cliruntime.InternalCommand, "ssh-server"},
			cliruntime.InternalCommand,
		},
		{"workspace up routes to host", []string{cmdWorkspace, "up", "."}, cmdWorkspace},
		{"workspace ssh routes to host", []string{cmdWorkspace, "ssh", "my-ws"}, cmdWorkspace},
		{"provider list routes to host", []string{cmdProvider, cmdList}, cmdProvider},
		{"bare root", []string{}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found, _, err := rootCmd.Find(tc.args)
			require.NoError(t, err)
			assert.Equal(t, tc.want, cliruntime.TopLevelCommand(found))
		})
	}
}

func TestLogFormatFromArgs(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  string
		want string
	}{
		{"absent returns empty", []string{cmdProvider, cmdList}, "", ""},
		{
			"space-separated",
			[]string{"up", cliruntime.FlagLogFormat, cliruntime.LogFormatJSON},
			"",
			cliruntime.LogFormatJSON,
		},
		{
			"equals-form",
			[]string{cliruntime.FlagLogFormat + "=" + cliruntime.LogFormatJSON, "up"},
			"",
			cliruntime.LogFormatJSON,
		},
		{
			"flag before unknown command",
			[]string{cliruntime.FlagLogFormat, cliruntime.LogFormatLogfmt, "bogus"},
			"",
			cliruntime.LogFormatLogfmt,
		},
		{
			"trailing flag with no value returns empty",
			[]string{"up", cliruntime.FlagLogFormat},
			"",
			"",
		},
		{
			"environment fills in when the flag is absent",
			[]string{"up"},
			cliruntime.LogFormatJSON,
			cliruntime.LogFormatJSON,
		},
		{
			"flag wins over environment",
			[]string{"up", cliruntime.FlagLogFormat, cliruntime.LogFormatText},
			cliruntime.LogFormatJSON,
			cliruntime.LogFormatText,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvLogFormat, tc.env)
			assert.Equal(t, tc.want, cliruntime.LogFormatFromArgs(tc.args))
		})
	}
}

func TestIsMachineLogFormat(t *testing.T) {
	assert.True(t, cliruntime.IsMachineLogFormat(cliruntime.LogFormatJSON))
	assert.True(t, cliruntime.IsMachineLogFormat(cliruntime.LogFormatLogfmt))
	assert.False(t, cliruntime.IsMachineLogFormat(cliruntime.LogFormatText))
	assert.False(t, cliruntime.IsMachineLogFormat(""))
}

func TestIsMachineConsumer(t *testing.T) {
	cases := []struct {
		name       string
		logFormat  string
		isInternal bool
		devsyUI    string
		want       bool
	}{
		{"internal subtree", "", true, "", true},
		{"desktop provenance", "", false, config.BoolTrue, true},
		{"explicit json", cliruntime.LogFormatJSON, false, "", true},
		{"explicit logfmt", cliruntime.LogFormatLogfmt, false, "", true},
		{"explicit text is human", cliruntime.LogFormatText, false, "", false},
		{"internal wins over text", cliruntime.LogFormatText, true, "", true},
		{"desktop wins over text", cliruntime.LogFormatText, false, config.BoolTrue, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvUI, tc.devsyUI)
			assert.Equal(t, tc.want, cliruntime.IsMachineConsumer(tc.logFormat, tc.isInternal))
		})
	}
}

func TestIsMachineConsumer_TTYFallback(t *testing.T) {
	t.Setenv(config.EnvUI, "")
	assert.True(t, cliruntime.IsMachineConsumer("", false),
		"non-terminal stderr with no explicit format should be machine mode")
}

func TestConfigureOutput_SilencesCobra(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		isInternal bool
		wantSilent bool
	}{
		{
			"json machine",
			[]string{"up", cliruntime.FlagLogFormat, cliruntime.LogFormatJSON},
			false,
			true,
		},
		{
			"logfmt machine",
			[]string{"up", cliruntime.FlagLogFormat, cliruntime.LogFormatLogfmt},
			false,
			true,
		},
		{
			"explicit text is human",
			[]string{"up", cliruntime.FlagLogFormat, cliruntime.LogFormatText},
			false,
			false,
		},
		{"internal stays silent", []string{cliruntime.InternalCommand}, true, true},
	}

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvUI, "")
			rootCmd, globalFlags := BuildRoot()
			os.Args = append([]string{devsy}, tc.args...)
			machineMode := cliruntime.ConfigureOutput(
				rootCmd,
				globalFlags,
				tc.isInternal,
				rootPathManager,
			)
			assert.Equal(t, tc.wantSilent, machineMode)
			assert.True(t, rootCmd.SilenceErrors)
			assert.Equal(t, tc.wantSilent, rootCmd.SilenceUsage)
		})
	}
}

func TestConfigureOutput_SelectsDiagnosticLogFormat(t *testing.T) {
	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })

	cases := []struct {
		name string
		flag string
	}{
		{name: cliruntime.LogFormatJSON, flag: cliruntime.LogFormatJSON},
		{name: "logfmt", flag: cliruntime.LogFormatLogfmt},
		{name: "text", flag: cliruntime.LogFormatText},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rootCmd, globalFlags := BuildRoot()
			globalFlags.LogLevel = log.LevelInfoName
			os.Args = []string{devsy, cliruntime.FlagLogFormat, tc.flag}
			cliruntime.ConfigureOutput(rootCmd, globalFlags, false, rootPathManager)

			var sink bytes.Buffer
			remove := log.AddSink(&sink)
			defer remove()
			log.Infof("root format test")
			_ = log.Sync()
			lines := strings.Split(strings.TrimSpace(sink.String()), "\n")
			if len(lines) == 0 || lines[0] == "" {
				t.Fatalf("no diagnostic line captured: %q", sink.String())
			}
			assertDiagnosticLogFormat(t, tc.flag, lines[len(lines)-1])
		})
	}
}

func assertDiagnosticLogFormat(t *testing.T, format, line string) {
	t.Helper()
	assertions := map[string]func(*testing.T, string){
		cliruntime.LogFormatJSON:   assertJSONLogLine,
		cliruntime.LogFormatLogfmt: assertLogfmtLine,
		cliruntime.LogFormatText:   assertTextLogLine,
	}
	assertion, ok := assertions[format]
	if !ok {
		t.Fatalf("unexpected log format %q", format)
	}
	assertion(t, line)
}

func assertJSONLogLine(t *testing.T, line string) {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		t.Fatalf("log line is not JSON: %v (%q)", err, line)
	}
}

func assertLogfmtLine(t *testing.T, line string) {
	t.Helper()
	if !strings.Contains(line, "level=info") || !strings.Contains(line, "msg=") {
		t.Fatalf("log line is not logfmt: %q", line)
	}
}

func assertTextLogLine(t *testing.T, line string) {
	t.Helper()
	if !strings.Contains(line, "INFO") || !strings.Contains(line, "root format test") {
		t.Fatalf("log line is not text: %q", line)
	}
}

func TestConfigureOutput_DefaultMachineModeUsesJSONLogs(t *testing.T) {
	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })
	rootCmd, globalFlags := BuildRoot()
	globalFlags.LogLevel = log.LevelInfoName
	os.Args = []string{devsy, cliruntime.InternalCommand}
	assert.True(t, cliruntime.ConfigureOutput(rootCmd, globalFlags, true, rootPathManager))

	var sink bytes.Buffer
	remove := log.AddSink(&sink)
	defer remove()
	log.Infof("machine default test")
	_ = log.Sync()

	line := strings.TrimSpace(sink.String())
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record), "machine-mode default log: %q", line)
}

func TestExitCodeForErrorPreservesWorkspaceCommandExit(t *testing.T) {
	for _, machine := range []bool{false, true} {
		err := fmt.Errorf("execute workspace command: %w", &workspace.CommandExitError{Code: 17})
		assert.Equal(t, 17, cliruntime.ExitCodeForError(err, cliruntime.MachineMode(machine)))
	}
}
