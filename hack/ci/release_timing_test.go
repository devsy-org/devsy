package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const releaseTimingRun = `{"id":7,"head_branch":"v1.37.1","run_attempt":3,"status":"completed","conclusion":"success",
"path":".github/workflows/release.yml","created_at":"2026-12-28T21:00:00Z"}`

const releaseTimingJobs = testRunPath + "/jobs?filter=all&per_page=100"

func TestReleaseTimingAcrossAttempts(t *testing.T) {
	jobs := `[{
		"total_count":6,"jobs":[
		{"name":"Build Desktop App (macos)","created_at":"2026-12-28T21:30:00Z",
		 "started_at":"2026-12-28T21:36:00Z","completed_at":"2026-12-28T21:50:00Z","conclusion":"success"},
		{"name":"Finalize Release","created_at":"2026-12-28T21:25:00Z",
		 "completed_at":"2026-12-28T21:25:00Z","conclusion":"skipped"},
		{"name":"Build Desktop App (macos)","labels":["macos-latest"],"created_at":"2026-12-28T21:10:00Z",
		 "started_at":"2026-12-28T21:10:00Z","completed_at":"2026-12-28T21:25:00Z","conclusion":"cancelled"}
	]}, {
		"total_count":6,"jobs":[
		{"name":"Finalize Release","created_at":"2026-12-28T21:55:00Z",
		 "completed_at":"2026-12-28T21:56:00Z","conclusion":"success"},
		{"name":"Build Desktop App (macos)","labels":["macos-latest"],"created_at":"2026-12-28T21:58:00Z",
		 "started_at":"2026-12-28T21:10:00Z","completed_at":"2026-12-28T21:25:00Z","conclusion":"cancelled"},
		{"name":"Finalize Release","created_at":"2026-12-28T22:05:00Z",
		 "completed_at":"2026-12-28T22:06:00Z","conclusion":"success"}
	]}]`
	fake := &rerunFakeRunner{
		outputs: map[string]string{testRunPath: releaseTimingRun, releaseTimingJobs: jobs},
	}
	var stdout bytes.Buffer
	cmd := rerunCommand{runner: fake, stdout: &stdout}
	require.NoError(t, cmd.releaseReport(t.Context(), testRepo, []int64{7}))
	rows := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	require.Len(t, rows, 2)
	require.Equal(
		t,
		[]string{"7", `"v1.37.1"`, "success", "3", "1", "10m0s", "26m0s", "14m0s", "6m0s", "56m0s"},
		strings.Fields(rows[1]),
	)
	require.Equal(
		t,
		[]string{"api " + testRunPath, "api --paginate --slurp " + releaseTimingJobs},
		fake.calls,
	)
}

func TestReleaseTimingNoFinish(t *testing.T) {
	const inProgress = "in_progress"
	start := time.Date(2026, 12, 28, 19, 0, 0, 0, time.UTC)
	failed := releaseJob{
		Created: start.Add(time.Minute), Started: start.Add(2 * time.Minute),
		Name: macPackaging, Conclusion: resultFailure, RunnerID: 1,
		Labels: []string{"macos-latest"}, CompletedAt: rawTime(start.Add(10 * time.Minute)),
	}
	timing := releaseTiming{created: start}
	timing.run.ghRun = ghRun{ID: 42, Attempt: 1, Status: inProgress, HeadBranch: "main"}
	timing.observe(&failed)
	var out bytes.Buffer
	timing.write(&out)
	require.Equal(
		t,
		[]string{"42", `"main"`, inProgress, "1", "0", "1m0s", "-", "-", "-", "-"},
		strings.Fields(out.String()),
	)
	require.Equal(t, "-", elapsed(start.Add(time.Second), start))
}

func TestReleaseTimingRefusesIncompleteData(t *testing.T) {
	for _, tc := range []struct{ name, run, jobs, message string }{
		{"another workflow", failedRun, "[]", "not a Release"},
		{"missing job page", releaseTimingRun, `[{"total_count":2,"jobs":[]}]`, "incomplete"},
		{"changed job count", releaseTimingRun, `[{"total_count":1,"jobs":[]},{"total_count":0,"jobs":[]}]`, "inconsistent"},
		{"bad clock", strings.Replace(releaseTimingRun, "2026-12-28T21:00:00Z", "bad", 1), "[]", "creation time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &rerunFakeRunner{
				outputs: map[string]string{testRunPath: tc.run, releaseTimingJobs: tc.jobs},
			}
			var out bytes.Buffer
			cmd := rerunCommand{runner: fake, stdout: &out}
			require.ErrorContains(
				t,
				cmd.releaseReport(t.Context(), testRepo, []int64{7}),
				tc.message,
			)
			require.Empty(t, out.String())
		})
	}
}

func TestReleaseTimingNeedsPositiveIDs(t *testing.T) {
	for _, args := range [][]string{{}, {"0"}, {"7", "x"}, {"-1"}} {
		var out bytes.Buffer
		require.Equal(t, 2, runCLI(append([]string{releaseTimingName}, args...), &out, io.Discard))
		require.Empty(t, out.String())
	}
}
