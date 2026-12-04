package command

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const combinedOutputFixture = "synthetic-combined-output-value"

func combinedOutputEnvironment() []string {
	return []string{"DEVSY_TEST_COMBINED_TOKEN=" + combinedOutputFixture}
}

func TestCombinedOutputErrorMasksTheCause(t *testing.T) {
	cause := errors.New("exit failed with " + combinedOutputFixture)
	err := WrapCombinedOutputError("public output", cause, combinedOutputEnvironment())
	require.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), "public output")
	assert.NotContains(t, err.Error(), combinedOutputFixture)
	assert.True(t, MatchErrorOutput(err, func(s string) bool {
		return s == "public output: "+cause.Error()
	}))
}

func TestCombinedOutputErrorMasksTheCauseWithoutOutput(t *testing.T) {
	cause := errors.New("exit failed with " + combinedOutputFixture)
	for _, output := range []string{"", " \n\t"} {
		err := WrapCombinedOutputError(output, cause, combinedOutputEnvironment())
		require.ErrorIs(t, err, cause)
		assert.NotContains(t, err.Error(), combinedOutputFixture)
		assert.Contains(t, err.Error(), "exit failed")
		assert.True(t, MatchErrorOutput(err, func(value string) bool {
			return value == cause.Error()
		}))
	}
}

func TestCombinedOutputKeepsCleanTypedExitFormatting(t *testing.T) {
	cmd := foldedChild(t, "", "quiet diagnostic")
	_, err := cmd.Output()
	var cause *exec.ExitError
	require.ErrorAs(t, err, &cause)
	require.Equal(t, 3, cause.ExitCode())
	require.NotEmpty(t, cause.Stderr)

	for _, tc := range []struct {
		name, output, want string
	}{
		{"newline-terminated", "public progress\n", "public progress: " + cause.Error()},
		{"whitespace-only", strings.Repeat(" ", maxCommandDiagnosticBytes+1), cause.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := WrapCombinedOutputError(tc.output, cause, nil)
			require.ErrorIs(t, err, cause)
			assert.Equal(t, tc.want, err.Error())
			assert.True(t, MatchErrorOutput(err, func(value string) bool {
				return value == tc.want
			}))
		})
	}

	const registered = "\n synthetic-exit-token \n"
	wrapped := WrapCombinedOutputError(registered, cause, []string{"TEST_TOKEN=" + registered})
	assert.Equal(t, "***: "+cause.Error(), wrapped.Error())
	require.ErrorIs(t, wrapped, cause)
}

func TestCombinedOmissionMatchesOnlyTheRawCauseForWhitespaceOutput(t *testing.T) {
	for _, input := range [][2]int{
		{maxCommandDiagnosticBytes + 1, 8},
		{3, maxCommandDiagnosticBytes + 1},
	} {
		cause := errors.New(strings.Repeat("x", input[1]))
		err := WrapCombinedOutputError(strings.Repeat(" ", input[0]), cause, nil)
		require.ErrorIs(t, err, cause)
		assert.Contains(t, err.Error(), omittedCommandDiagnostic)
		assert.True(t, MatchErrorOutput(err, func(value string) bool {
			return value == cause.Error()
		}))
	}
}

func TestCombinedOutputMasksRegisteredWhitespaceBeforeFormatting(t *testing.T) {
	const canary = "synthetic-whitespace-credential"
	for _, value := range []string{"  " + canary, canary + "  ", "\n  " + canary + "\n"} {
		err := WrapCombinedOutputError(value, errors.New("failed"), []string{"TEST_TOKEN=" + value})
		assert.False(t, strings.Contains(err.Error(), canary))
	}
}

func TestCombinedOutputErrorMasksAFoldedHeaderInTheCause(t *testing.T) {
	const folded = "synthetic-folded-cause-value"
	cause := errors.New("request failed\nAuthorization: Bearer\n " + folded)
	for _, output := range []string{"", "public output"} {
		err := WrapCombinedOutputError(output, cause, nil)
		require.ErrorIs(t, err, cause)
		assert.NotContains(t, err.Error(), folded)
		assert.Contains(t, err.Error(), "request failed")
	}
}

func TestCombinedOutputErrorMasksDecodedCredentialInTheCause(t *testing.T) {
	const fixture = "synthetic-decoded-cause"
	cause := errors.New(`"Cookie\u003a ` + fixture + `"`)
	err := WrapCombinedOutputError("public output", cause, nil)
	require.ErrorIs(t, err, cause)
	assert.False(t, strings.Contains(err.Error(), fixture))
}

func TestCombinedOutputErrorKeepsAPublicCauseUnwrapped(t *testing.T) {
	cause := errors.New("exit failed")
	assert.Same(t, cause, WrapCombinedOutputError("", cause, combinedOutputEnvironment()))
	assert.NoError(t, WrapCombinedOutputError("output", nil, nil))
}

func TestCombinedOutputErrorMasksContinuationAfterAllowanceExhaustion(t *testing.T) {
	const fixture = "synthetic-combined-continuation"
	escaped := strings.Repeat(`\u0061`, 180)
	output := "public prefix\n" + `{"state":"` + escaped + "\"}\nAuthorization:"
	cause := errors.New(" Bearer " + fixture)
	err := WrapCombinedOutputError(output, cause, nil)
	require.ErrorIs(t, err, cause)
	assert.False(t, strings.Contains(err.Error(), fixture))
}

func TestCombinedOutputErrorOmitsOutputPastDiagnosticCap(t *testing.T) {
	cause := errors.New("fixture failure")
	const fixture = "public output"
	padding := maxCommandDiagnosticBytes - len(fixture) - len(cause.Error()) - len(": ")
	atLimit := strings.Repeat("a", padding) + fixture
	wrapped := WrapCombinedOutputError(atLimit, cause, nil)
	assert.Equal(t, atLimit+": "+cause.Error(), wrapped.Error())

	overLimit := atLimit + "b"
	wrapped = WrapCombinedOutputError(overLimit, cause, nil)
	require.ErrorIs(t, wrapped, cause)
	assert.Equal(t, omittedCommandDiagnostic+": command failed: ***", wrapped.Error())
	assert.True(t, MatchErrorOutput(wrapped, func(s string) bool {
		return s == overLimit+": "+cause.Error()
	}))
}

func TestCombinedDisplayCountsSeparatorAtCap(t *testing.T) {
	const rawCause = "Cookie: abc"
	const safeCause = "Cookie: ***"
	for _, delta := range []int{-1, 0, 1} {
		size := maxCommandDiagnosticBytes + delta - len(": "+safeCause)
		output := strings.Repeat("a", size)
		got := WrapCombinedOutputError(output, errors.New(rawCause), nil).Error()
		want := output + ": " + safeCause
		if delta > 0 {
			want = omittedCommandDiagnostic + ": command failed: ***"
		}
		assert.Equal(t, len(want), len(got), "delta %d", delta)
		assert.True(t, got == want, "composition mismatch at delta %d", delta)
	}
}

func BenchmarkCombinedDiagnosticAtDisplayLimit(b *testing.B) {
	const causeText = "Cookie: abc"
	cause := errors.New(causeText)
	output := strings.Repeat("a", maxCommandDiagnosticBytes-len(": "+causeText))
	b.SetBytes(maxCommandDiagnosticBytes)
	b.ReportAllocs()
	for b.Loop() {
		_ = WrapCombinedOutputError(output, cause, nil).Error()
	}
}

func TestCombinedOmissionDisplayCountsBothSeparatorsAtCap(t *testing.T) {
	cause := errors.New(strings.Repeat("a", maxCommandDiagnosticBytes+1))
	const summary = "command failed: ***"
	const suffix = "\n" + omittedCommandDiagnostic + ": " + summary
	for _, delta := range []int{-1, 0, 1} {
		prefix := strings.Repeat("b", maxCommandDiagnosticBytes+delta-len(suffix))
		got := WrapCombinedOutputError(prefix+"\n", cause, nil).Error()
		want := prefix + suffix
		if delta > 0 {
			want = omittedCommandDiagnostic + ": " + summary
		}
		assert.Equal(t, len(want), len(got), "delta %d", delta)
		assert.True(t, got == want, "composition mismatch at delta %d", delta)
	}
}

func TestWrapCommandErrorCapsAggregateDiagnostic(t *testing.T) {
	stderr := strings.Repeat("a", maxCommandDiagnosticBytes/2)
	stdout := strings.Repeat("b", maxCommandDiagnosticBytes/2)
	cause := &exec.ExitError{Stderr: []byte(stderr)}
	wrapped := WrapCommandErrorWithEnvironment([]byte(stdout), cause, nil)
	require.ErrorIs(t, wrapped, cause)
	assert.Equal(t, stdout+"\n"+omittedCommandDiagnostic+"\n"+cause.Error(), wrapped.Error())
}

func TestWrapCommandErrorKeepsCauseWhenStdoutAndCauseExceedCap(t *testing.T) {
	const fixture = "synthetic-cause-value"
	cause := errors.New("fixture failure\nCookie: " + fixture)
	stdout := []byte(strings.Repeat("a", maxCommandDiagnosticBytes))
	wrapped := WrapCommandErrorWithEnvironment(stdout, cause, nil)
	require.ErrorIs(t, wrapped, cause)
	assert.Equal(t, omittedCommandDiagnostic+"\ncommand failed: ***", wrapped.Error())
}
