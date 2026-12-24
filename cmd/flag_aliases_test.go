package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	formatJSON = "json"
	flagHelp   = "--help"
)

func TestGlobalFlags_LogFormat(t *testing.T) {
	t.Setenv("DEVSY_LOG_FORMAT", "")
	rootCmd, globalFlags := BuildRoot()
	assert.Equal(t, "auto", globalFlags.LogFormat)
	rootCmd.SetArgs([]string{cliruntime.FlagLogFormat, formatJSON, "--version"})
	require.NoError(t, rootCmd.Execute())
	assert.Equal(t, formatJSON, globalFlags.LogFormat)
}

func TestGlobalFlags_NoStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{name: "default", args: []string{"ci", flagHelp}},
		{name: "before command", args: []string{"--no-status", "ci", flagHelp}, want: true},
		{name: "after command", args: []string{"ci", "--no-status", flagHelp}, want: true},
		{name: "explicit false", args: []string{"ci", "--no-status=false", flagHelp}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootCmd, globalFlags := BuildRoot()
			var out bytes.Buffer
			rootCmd.SetOut(&out)
			rootCmd.SetErr(&out)
			rootCmd.SetArgs(tc.args)
			require.NoError(t, rootCmd.Execute())
			assert.Equal(t, tc.want, globalFlags.NoStatus)
			assert.Contains(t, out.String(), "--no-status")
			assert.Contains(
				t,
				strings.Join(strings.Fields(out.String()), " "),
				"Suppress live CLI progress messages; preserve results, errors, and recorded events",
			)
		})
	}
}
