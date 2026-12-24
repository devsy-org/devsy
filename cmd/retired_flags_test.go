package cmd

import (
	"bytes"
	"testing"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const replaceVerbosity = "--log-level info, debug or trace"

func TestRetiredFlagsFailWithReplacement(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"debug", []string{"ci", "--debug"}, "unknown flag: --debug (removed, use --log-level debug)"},
		{"verbose", []string{"ci", "--verbose"}, replaceVerbosity},
		{"short v", []string{"ci", "-v"}, replaceVerbosity},
		{"stacked v", []string{"ci", "-vv"}, replaceVerbosity},
		{"quiet", []string{"ci", "--quiet"}, "use --log-level error"},
		{"short q", []string{"ci", "-q"}, "use --log-level error"},
		{
			"provider versions json",
			[]string{"provider", "versions", "--json"},
			"use --result-format json",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootCmd, _ := BuildRoot()
			rootCmd.SetOut(&bytes.Buffer{})
			rootCmd.SetErr(&bytes.Buffer{})
			rootCmd.SetArgs(tc.args)
			err := rootCmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestLogOutputIsAnAliasForLogFormat(t *testing.T) {
	for _, args := range [][]string{
		{"--log-output", cliruntime.LogFormatJSON},
		{"--log-output=json"},
	} {
		rootCmd, globalFlags := BuildRoot()
		require.NoError(t, rootCmd.PersistentFlags().Parse(args))
		assert.Equal(t, cliruntime.LogFormatJSON, globalFlags.LogFormat)
		assert.Equal(t, cliruntime.LogFormatJSON, cliruntime.LogFormatFromArgs(args))
	}
}

func TestRetiredFlagErrorLeavesOtherErrorsAlone(t *testing.T) {
	rootCmd, _ := BuildRoot()
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"ci", "--no-such-flag"})
	err := rootCmd.Execute()
	require.Error(t, err)
	assert.Equal(t, "unknown flag: --no-such-flag", err.Error())
}
