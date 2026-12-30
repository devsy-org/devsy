package mcp

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func invocation(id, hook string, state workspacelogs.InvocationState) workspacelogs.Record {
	return workspacelogs.Record{
		Kind: workspacelogs.KindInvocation, InvocationID: id, Hook: hook, State: state,
	}
}

func TestSetupStepsReportsFailedHookAfterSuccessfulCommand(t *testing.T) {
	steps := newSetupSteps(8)
	steps.add(&workspacelogs.ReadResponse{
		Active: true,
		Run:    workspacelogs.RunSummary{CommandState: workspacelogs.CommandSucceeded},
		Records: []workspacelogs.Record{
			invocation("a", "onCreateCommand", workspacelogs.InvocationSkipped),
			invocation("b", "postCreateCommand", workspacelogs.InvocationDeferred),
			{Kind: workspacelogs.KindOutput, InvocationID: "b", Text: "0123456789"},
		},
	})

	running := steps.result()
	assert.False(t, running.Done)
	assert.False(t, running.Failed)

	steps.add(&workspacelogs.ReadResponse{
		Complete: true,
		Run:      workspacelogs.RunSummary{CommandState: workspacelogs.CommandSucceeded},
		Records: []workspacelogs.Record{
			invocation("b", "postCreateCommand", workspacelogs.InvocationFailed),
		},
	})
	out := steps.result()

	assert.True(t, out.Done)
	assert.True(t, out.Failed)
	assert.Len(t, out.Steps, 1)
	assert.Equal(t, "23456789", out.Steps[0].Output)
	assert.True(t, out.Steps[0].Truncated)
}

func TestSetupStepsReportsAbandonedAndCanceledWork(t *testing.T) {
	for name, state := range map[string]workspacelogs.InvocationState{
		"abandoned": workspacelogs.InvocationDeferred,
		"canceled":  workspacelogs.InvocationCanceled,
	} {
		t.Run(name, func(t *testing.T) {
			steps := newSetupSteps(8)
			steps.add(&workspacelogs.ReadResponse{
				Run:     workspacelogs.RunSummary{CommandState: workspacelogs.CommandSucceeded},
				Records: []workspacelogs.Record{invocation("a", "postCreateCommand", state)},
			})
			out := steps.result()

			assert.True(t, out.Done)
			assert.True(t, out.Failed)
		})
	}
}

func TestSetupStepsWaitsForActiveProducers(t *testing.T) {
	steps := newSetupSteps(8)
	steps.add(&workspacelogs.ReadResponse{
		Active: true,
		Run:    workspacelogs.RunSummary{CommandState: workspacelogs.CommandSucceeded},
	})

	assert.False(t, steps.result().Done)
}

func TestSetupLogsArgs(t *testing.T) {
	args := setupLogsArgs(
		&flags.GlobalFlags{Context: "work", Owner: platform.SelfOwnerFilter},
		setupLogsInput{Name: "demo", RunID: "run-123", Hook: "postCreateCommand"}, "abc",
	)

	assert.Equal(t, []string{
		"workspace",
		"logs",
		"demo",
		"--source=setup",
		"--result-format=json",
		"--context=work",
		"--owner=self",
		"--run=run-123",
		"--hook=postCreateCommand",
		"--after=abc",
	}, args)
}

func TestSetupLogsPinsTheFirstPage(t *testing.T) {
	const original = "original"
	read := func(in setupLogsInput, after string) (*workspacelogs.ReadResponse, error) {
		page := &workspacelogs.ReadResponse{Run: workspacelogs.RunSummary{RunID: original}}
		if after == "" {
			page.HasMore = true
			page.NextCursor = "next-page"
			page.Records = []workspacelogs.Record{
				invocation("step", "build", workspacelogs.InvocationRunning),
			}
		} else {
			require.Equal(t, "next-page", after)
			require.Equal(t, original, in.RunID)
			page.Complete = true
			page.Records = []workspacelogs.Record{
				invocation("step", "build", workspacelogs.InvocationFailed),
			}
		}
		return page, nil
	}
	got, err := collectSetupLogs(setupLogsInput{}, read)
	require.NoError(t, err)
	assert.Equal(t, original, got.RunID)
	assert.False(t, got.Incomplete)
	assert.True(t, got.Failed)
	require.Len(t, got.Steps, 1)
	assert.Equal(t, "failed", got.Steps[0].State)

	_, err = collectSetupLogs(setupLogsInput{RunID: "different"}, read)
	assert.ErrorContains(t, err, "unexpected run ID")
}

func TestSetupLogsStopsAtPageLimit(t *testing.T) {
	page := &workspacelogs.ReadResponse{
		Run: workspacelogs.RunSummary{RunID: "long-run"}, HasMore: true,
	}
	count := 0
	got, err := collectSetupLogs(
		setupLogsInput{},
		func(setupLogsInput, string) (*workspacelogs.ReadResponse, error) {
			count++
			require.LessOrEqual(t, count, setupLogsMaxPages)
			return page, nil
		},
	)
	require.NoError(t, err)
	assert.True(t, got.Incomplete)
	assert.Equal(t, setupLogsMaxPages, count)
}

func TestWithoutStatusEvents(t *testing.T) {
	logs := "{\"kind\":\"status\",\"phase\":\"ready\"}\nbuild output\n{\"kind\":\"task\"}\n"

	assert.Equal(t, "build output\n{\"kind\":\"task\"}\n", withoutStatusEvents(logs))
}
