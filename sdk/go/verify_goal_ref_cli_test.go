package devsy

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fixtureDeliveryCommit = "0123456789abcdef0123456789abcdef01234567"

func TestVerifyGoalRefCLI(t *testing.T) {
	run := newGoalVerificationCLI(t, goalVerificationBinary(t))
	run.client.opts.Env = append(run.client.opts.Env, "PATH="+os.Getenv("PATH"))
	saveEvidenceRefFixture(t, run.dir)
	path := filepath.Join(run.dir, goalEvidenceFile)
	check(t, os.WriteFile(path, []byte("changed locally"), 0o600))

	t.Run("matched commit", func(t *testing.T) {
		expectRefCommit(t, run, fixtureDeliveryCommit, true)
	})
	t.Run("different commit", func(t *testing.T) {
		expectRefCommit(t, run, strings.Repeat("b", 40), false)
	})
	t.Run("missing ref", func(t *testing.T) {
		verdict, err := run.client.VerifyGoalRef(t.Context(), run.dir, "missing", GoalRefOptions{})
		reported, ok := errors.AsType[*Error](err)
		if verdict != nil || !ok || reported.ExitCode != 128 {
			t.Fatalf("missing ref should preserve Git's exit status: %+v, %v", verdict, err)
		}
	})
}

func expectRefCommit(t *testing.T, run goalVerificationCLI, commit string, wantMet bool) {
	t.Helper()
	verdict, err := run.client.VerifyGoalRef(t.Context(), run.dir, goalEvidenceID, GoalRefOptions{
		RequireDelivered: true,
		RequireCommit:    commit,
	})
	check(t, err)
	if verdict.RequirementsMet != wantMet || !verdict.Matches || verdict.Outcome != goalDelivered {
		t.Fatalf("expected intact delivery and requirements met = %t: %+v", wantMet, verdict)
	}
}

func saveEvidenceRefFixture(t *testing.T, repo string) {
	t.Helper()
	git := func(cmd *exec.Cmd, input string) string {
		cmd.Dir = repo
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v: %s", cmd.Args[1:], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	ctx := t.Context()
	git(exec.CommandContext(ctx, "git", "init", "--quiet", "--template="), "")
	record := git(exec.CommandContext(ctx, "git", "hash-object", "-w", "--", goalRecordFile), "")
	evidence := git(
		exec.CommandContext(ctx, "git", "hash-object", "-w", "--", goalEvidenceFile),
		"",
	)
	entries := fmt.Sprintf(
		"100644 blob %s\t%s\n100644 blob %s\t%s\n",
		record,
		goalRecordFile,
		evidence,
		goalEvidenceFile,
	)
	tree := git(exec.CommandContext(ctx, "git", "mktree"), entries)
	object := "tree " + tree + "\nauthor Fixture <fixture@example.invalid> 1 +0000\n" +
		"committer Fixture <fixture@example.invalid> 1 +0000\n\nEvidence fixture\n"
	stored := git(
		exec.CommandContext(ctx, "git", "hash-object", "-w", "-t", "commit", "--stdin"),
		object,
	)
	refUpdate := "update refs/devsy/goals/" + goalEvidenceID + "/evidence " + stored + "\n"
	git(exec.CommandContext(ctx, "git", "update-ref", "--stdin"), refUpdate)
}
