package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPackSuitesSharesJobsOnlyBetweenEqualSetups(t *testing.T) {
	t.Parallel()
	linux := func(label string, seconds int) Suite {
		return Suite{
			Label: label, Group: groupIntegration, Runner: matrixUbuntuRunner,
			Seconds: seconds, JobTimeoutMinutes: 45,
		}
	}
	host := linux("host", 10)
	host.HostSetup = []string{"remove-docker"}

	jobs := packSuites([]Suite{linux("a", 100), linux("b", 500), linux("c", 200), host}, 600)

	var got []string
	for _, job := range jobs {
		got = append(got, newJobEntry(job).Labels)
	}
	require.Equal(t, []string{"b,a", "c", "host"}, got)
	require.Equal(t, 90, newJobEntry(jobs[0]).JobTimeoutMinutes)
	require.Equal(t, "Test on ubuntu-latest: b, a", newJobEntry(jobs[0]).Title)
}

func TestEveryManifestSuiteIsPlannedOnce(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	opts := selectionOptions{mode: selectionModeFull, secretAvailable: true}

	jobs := 0
	const only = "ssh"
	for _, group := range []string{groupUnprivileged, groupIntegration, groupMicrosandbox} {
		entries := e2eMatrixEntries(m, group, opts)
		require.Len(t, jobLabels(entries), len(m.SuitesIn(group)))
		jobs += len(entries)
	}
	require.LessOrEqual(t, jobs, 25)

	opts.only = only
	entries := e2eMatrixEntries(m, groupIntegration, opts)
	require.Equal(t, []string{only}, jobLabels(entries))
}

func TestSharedJobRunsEverySuiteAndNamesTheFailures(t *testing.T) {
	t.Parallel()
	const failing, passing = "first", "second"
	var out, summary bytes.Buffer
	var ran []string
	job := e2eJob{stdout: &out, summary: &summary, run: func(_ context.Context, s Suite) error {
		ran = append(ran, s.Label)
		if s.Label == failing {
			return errors.New("boom")
		}
		return nil
	}}

	err := job.all(context.Background(), []Suite{{Label: failing}, {Label: passing}})

	require.ErrorIs(t, err, errSuitesFailed)
	require.ErrorContains(t, err, failing)
	require.NotContains(t, err.Error(), passing)
	require.Equal(t, []string{failing, passing}, ran)
	require.Contains(t, out.String(), "::error title=E2E suite first failed::boom")
	require.Contains(t, summary.String(), "-f suite=first")
}
