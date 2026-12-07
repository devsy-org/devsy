package cmd

import (
	"bytes"
	"testing"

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
		{"log-output", []string{"ci", "--log-output", logFormatJSON}, "use --log-format"},
		{"log-output equals", []string{"--log-output=json", "ci"}, "use --log-format"},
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

func TestRetiredFlagErrorLeavesOtherErrorsAlone(t *testing.T) {
	rootCmd, _ := BuildRoot()
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"ci", "--no-such-flag"})
	err := rootCmd.Execute()
	require.Error(t, err)
	assert.Equal(t, "unknown flag: --no-such-flag", err.Error())
}

func TestLogFormatRejectsUnknownValue(t *testing.T) {
	assert.NoError(t, validateLogFormat(""))
	for _, format := range validLogFormats {
		assert.NoError(t, validateLogFormat(format))
	}
	assert.ErrorContains(t, validateLogFormat("raw"), `invalid log format "raw"`)
}
