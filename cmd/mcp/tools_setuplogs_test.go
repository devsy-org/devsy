package mcp

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/stretchr/testify/assert"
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
		&flags.GlobalFlags{Context: "work"},
		setupLogsInput{Name: "demo", Hook: "postCreateCommand"}, "abc",
	)

	assert.Equal(t, []string{
		"workspace", "logs", "demo", "--source=setup", "--result-format=json",
		"--context=work", "--hook=postCreateCommand", "--after=abc",
	}, args)
}

func TestWithoutStatusEvents(t *testing.T) {
	logs := "{\"kind\":\"status\",\"phase\":\"ready\"}\nbuild output\n{\"kind\":\"task\"}\n"

	assert.Equal(t, "build output\n{\"kind\":\"task\"}\n", withoutStatusEvents(logs))
}
