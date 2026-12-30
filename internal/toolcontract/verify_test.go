package toolcontract_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	verifyChild     = "agent-verify-test-child"
	requireDelivery = "--require-delivered"
	requireCommit   = "--require-commit"
	commit40        = "0123456789abcdef0123456789abcdef01234567"
	commit64        = commit40 + "89abcdef0123456789abcdef"
	recordName      = "record.json"
	recordID        = "check-evidence"
	changedFile     = "check.log"
	removedFile     = "report.txt"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == verifyChild {
		os.Args = append(os.Args[:1], os.Args[2:]...)
		cmd.Execute()
	}
	os.Exit(m.Run())
}

type verifyOutput struct {
	stdout string
	stderr string
	exit   int
}

func runVerify(t *testing.T, dir, format string, flags ...string) verifyOutput {
	t.Helper()
	home := t.TempDir()
	args := []string{verifyChild, "agent", "verify", dir, "--no-status"}
	args = append(args, flags...)
	if format != "" {
		args = append(args, "--result-format", format)
	}
	binary, err := os.Executable()
	require.NoError(t, err)
	//nolint:gosec // re-executes this test binary
	child := exec.CommandContext(t.Context(), binary, args...)
	child.Dir = home
	child.Env = append(child.Environ(),
		"HOME="+home, "USERPROFILE="+home, config.EnvHome+"="+home,
		config.EnvUI+"=", config.EnvConfig+"=", "DEVSY_RESULT_FORMAT=",
		config.EnvDisableTelemetry+"="+config.BoolTrue,
	)
	var stdout, stderr bytes.Buffer
	child.Stdout, child.Stderr = &stdout, &stderr
	if err := child.Run(); err != nil {
		var exited *exec.ExitError
		require.ErrorAs(t, err, &exited, "%s", stderr.String())
	}
	return verifyOutput{
		stdout: stdout.String(),
		stderr: stderr.String(),
		exit:   child.ProcessState.ExitCode(),
	}
}

func writeVerificationFixture(t *testing.T, outcome string) string {
	t.Helper()
	commit := ""
	if outcome == goal.OutcomeDelivered {
		commit = "a1b2c3"
	}
	return writeVerificationFixtureForCommit(t, outcome, commit)
}

func writeVerificationFixtureForCommit(t *testing.T, outcome, commit string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "evidence folder")
	require.NoError(t, os.Mkdir(dir, 0o700))
	gate := goal.Gate{Attempt: 1, Name: "test", Checker: goal.CheckerHost, Passed: true}
	for _, name := range []string{changedFile, removedFile} {
		content := []byte("checked " + name)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0o600))
		gate.Evidence = append(gate.Evidence, goal.Evidence{
			Path: name, SHA256: fmt.Sprintf("%x", sha256.Sum256(content)),
		})
	}
	record := goal.Record{
		ID:       recordID,
		Outcome:  outcome,
		Commit:   commit,
		Attempts: 1,
		Gates:    []goal.Gate{gate},
	}
	raw, err := json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, recordName), raw, 0o600))
	return dir
}

func decodeVerification(t *testing.T, stdout string) goal.Verification {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(stdout))
	var verdict goal.Verification
	require.NoError(t, decoder.Decode(&verdict), "%q", stdout)
	require.ErrorIs(t, decoder.Decode(new(any)), io.EOF, "%q", stdout)
	return verdict
}

func TestAgentVerifyMatchingEvidence(t *testing.T) {
	for _, outcome := range []string{goal.OutcomeDelivered, goal.OutcomeRejected, goal.OutcomeNeedsPerson} {
		t.Run(outcome, func(t *testing.T) {
			dir := writeVerificationFixture(t, outcome)
			for _, format := range []string{"json", ""} {
				got := runVerify(t, dir, format)
				require.Zero(t, got.exit, "%s", got.stderr)
				assert.Equal(t, goal.Verification{
					ID: recordID, Outcome: outcome, Matches: true, Problems: []string{},
				}, decodeVerification(t, got.stdout))
			}
		})
	}
}

func TestAgentVerifyRequiresDeliveryOnlyOnRequest(t *testing.T) {
	for _, outcome := range []string{goal.OutcomeDelivered, goal.OutcomeRejected, goal.OutcomeNeedsPerson, "new_outcome"} {
		t.Run(outcome, func(t *testing.T) {
			dir := writeVerificationFixture(t, outcome)
			plain := runVerify(t, dir, "json")
			require.Zero(t, plain.exit)
			gated := runVerify(t, dir, "json", requireDelivery)
			require.JSONEq(t, plain.stdout, gated.stdout)
			text := runVerify(t, dir, "text", requireDelivery)
			require.Equal(t, gated.exit, text.exit)
			if outcome == goal.OutcomeDelivered {
				require.Zero(t, gated.exit)
				require.Equal(t, "The record matches its evidence.\n", text.stdout)
			} else {
				require.Equal(t, 3, gated.exit)
				require.Contains(t, text.stdout, "not delivered ("+outcome+")")
			}
			require.NoError(t, os.Remove(filepath.Join(dir, removedFile)))
			mismatch := runVerify(t, dir, "", requireDelivery)
			require.Equal(t, 2, mismatch.exit)
			require.False(t, decodeVerification(t, mismatch.stdout).Matches)
		})
	}
}

func TestAgentVerifyRequiresExactDeliveredCommit(t *testing.T) {
	for _, tc := range []struct {
		name, outcome, recorded, expected string
		exit                              int
	}{
		{name: "40 characters", outcome: goal.OutcomeDelivered, recorded: commit40, expected: commit40},
		{name: "64 characters", outcome: goal.OutcomeDelivered, recorded: commit64, expected: commit64},
		{name: "same prefix", outcome: goal.OutcomeDelivered, recorded: commit64, expected: commit40, exit: 3},
		{name: "rejected", outcome: goal.OutcomeRejected, recorded: commit40, expected: commit40, exit: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeVerificationFixtureForCommit(t, tc.outcome, tc.recorded)
			want := fmt.Sprintf(
				`{"id":%q,"outcome":%q,"matches":true,"problems":[]}`,
				recordID,
				tc.outcome,
			)
			got := runVerify(t, dir, "json", requireCommit, tc.expected)
			require.Equal(t, tc.exit, got.exit, "%s", got.stderr)
			require.JSONEq(t, want, got.stdout)
			combined := runVerify(t, dir, "json", requireDelivery, requireCommit, tc.expected)
			require.Equal(t, tc.exit, combined.exit, "%s", combined.stderr)
			require.JSONEq(t, want, combined.stdout)
		})
	}
}

func TestAgentVerifyCommitText(t *testing.T) {
	dir := writeVerificationFixtureForCommit(t, goal.OutcomeDelivered, commit40)
	mismatch := runVerify(t, dir, "text", requireCommit, commit64)
	require.Equal(t, 3, mismatch.exit)
	require.Contains(
		t,
		mismatch.stdout,
		fmt.Sprintf("delivered commit is %q, not the required commit %q", commit40, commit64),
	)

	dir = writeVerificationFixtureForCommit(t, goal.OutcomeRejected, commit40)
	rejected := runVerify(t, dir, "text", requireCommit, commit40)
	require.Equal(t, 3, rejected.exit)
	require.Contains(t, rejected.stdout, "goal was not delivered (rejected)")
}

func TestAgentVerifyRejectsInvalidRequiredCommit(t *testing.T) {
	dir := writeVerificationFixtureForCommit(t, goal.OutcomeDelivered, commit40)
	for _, tc := range []struct {
		name, commit string
	}{
		{name: "empty"},
		{name: "abbreviated", commit: commit40[:39]},
		{name: "between full lengths", commit: commit64[:41]},
		{name: "overlong", commit: commit64 + "0"},
		{name: "uppercase", commit: strings.ToUpper(commit40)},
		{name: "nonhex", commit: "g" + commit40[1:]},
		{name: "revision", commit: "HEAD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runVerify(t, dir, "json", requireCommit+"="+tc.commit)
			require.Equal(t, 1, got.exit, "%s", got.stderr)
			require.Empty(t, got.stdout)
			require.Contains(t, got.stderr, "--require-commit needs a full Git commit ID")
		})
	}
	missing := runVerify(t, dir, "", requireCommit)
	require.Equal(t, 1, missing.exit, "%s", missing.stderr)
	require.Empty(t, missing.stdout)
	require.Contains(t, missing.stderr, "flag needs an argument: --require-commit")
}

func TestAgentVerifyReportsAllMismatches(t *testing.T) {
	dir := writeVerificationFixture(t, goal.OutcomeDelivered)
	require.NoError(t, os.WriteFile(filepath.Join(dir, changedFile), []byte("changed"), 0o600))
	require.NoError(t, os.Remove(filepath.Join(dir, removedFile)))
	got := runVerify(t, dir, "json")
	require.Equal(t, 2, got.exit, "%s", got.stderr)
	assert.Equal(t, goal.Verification{
		ID: recordID, Outcome: goal.OutcomeDelivered,
		Problems: []string{
			"test: evidence check.log was changed after the check",
			"test: evidence report.txt is missing",
		},
	}, decodeVerification(t, got.stdout))
	gated := runVerify(t, dir, "json", requireDelivery, requireCommit, commit40)
	require.Equal(t, 2, gated.exit, "%s", gated.stderr)
	require.JSONEq(t, got.stdout, gated.stdout)
}

func TestAgentVerifyText(t *testing.T) {
	for _, format := range []string{"text", "plain"} {
		t.Run(format, func(t *testing.T) {
			dir := writeVerificationFixture(t, goal.OutcomeDelivered)
			got := runVerify(t, dir, format)
			require.Zero(t, got.exit, "%s", got.stderr)
			assert.Equal(t, "The record matches its evidence.\n", got.stdout)

			require.NoError(t, os.Remove(filepath.Join(dir, removedFile)))
			got = runVerify(t, dir, format)
			require.Equal(t, 2, got.exit, "%s", got.stderr)
			assert.Equal(t, "test: evidence report.txt is missing\n", got.stdout)
		})
	}
}

func TestAgentVerifyRecordErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "missing", want: recordName},
		{name: "malformed", raw: "{", want: "unexpected end of JSON input"},
		{name: "null", raw: "null", want: "record must contain an id and outcome"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.raw != "" {
				require.NoError(
					t,
					os.WriteFile(filepath.Join(dir, recordName), []byte(tc.raw), 0o600),
				)
			}
			for _, flags := range [][]string{nil, {requireDelivery}, {requireCommit, commit40}} {
				got := runVerify(t, dir, "json", flags...)
				assert.Equal(t, 1, got.exit, "%s", got.stderr)
				assert.Empty(t, got.stdout)
				assert.Contains(t, got.stderr, tc.want)
			}
		})
	}
}
