package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/telemetry/analytics"
	devsyclient "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fields analytics may send. Adding a field means changing these lists
// on purpose: the lists are the allow-list the telemetry docs describe.
const (
	durationField = "duration_ms"
	countField    = "count"
)

var (
	baseEventFields = []string{
		analytics.KeyType, analytics.KeyMachineID, analytics.KeyTimestamp,
		"command", "version", "desktop", "is_ci", "is_interactive",
	}
	clientEventFields = []string{"provider", "source_type", "ide"}
	errorEventFields  = []string{"error_code"}
	timingEventFields = []string{
		durationField, "step_durations_ms", "failed_step", "provider_operations",
	}
	containerEventFields = []string{"in_container", "workspace_id"}
	gaugeEventFields     = []string{
		analytics.KeyType, analytics.KeyMachineID, analytics.KeyTimestamp,
		countField, "version", "desktop",
	}
	userFields = []string{
		analytics.KeyMachineID, analytics.KeyTimestamp, "os_name", "os_arch", "timezone",
	}
)

type recordingClient struct {
	events []analytics.Event
}

func (r *recordingClient) RecordEvent(event analytics.Event) { r.events = append(r.events, event) }
func (r *recordingClient) Flush()                            {}

// fakeWorkspaceClient answers the two calls the collector makes.
type fakeWorkspaceClient struct {
	devsyclient.BaseWorkspaceClient
}

func (fakeWorkspaceClient) Provider() string { return "docker" }

func (fakeWorkspaceClient) WorkspaceConfig() *provider.Workspace {
	return &provider.Workspace{
		Source: provider.WorkspaceSource{GitRepository: "https://example.invalid/repo.git"},
		IDE:    provider.WorkspaceIDEConfig{Name: "vscode"},
	}
}

func fields(m map[string]any) []string {
	return slices.Sorted(maps.Keys(m))
}

func allowed(groups ...[]string) []string {
	return slices.Sorted(slices.Values(slices.Concat(groups...)))
}

func newRecorder(t *testing.T) (*cliCollector, *recordingClient) {
	t.Helper()
	t.Setenv(config.EnvTelemetryDistinctID, "distinct-id-for-test")
	t.Setenv(config.EnvUI, "")
	t.Setenv(config.EnvWorkspaceUID, "")
	rec := &recordingClient{}
	return &cliCollector{
		analyticsClient: rec,
		cmd:             &cobra.Command{Use: "up"},
	}, rec
}

func TestCLIEventCarriesOnlyTheAllowedFields(t *testing.T) {
	t.Run("command alone", func(t *testing.T) {
		collector, rec := newRecorder(t)
		collector.RecordCLI(nil)

		require.Len(t, rec.events, 1)
		assert.Equal(t, allowed(baseEventFields), fields(rec.events[0]["event"]))
		assert.Equal(t, allowed(userFields), fields(rec.events[0]["user"]))
	})

	t.Run("every optional field present", func(t *testing.T) {
		collector, rec := newRecorder(t)
		t.Setenv(config.EnvWorkspaceUID, "workspace-uid-for-test")
		collector.SetClient(fakeWorkspaceClient{})
		collector.RecordCLI(errors.New("failed to open /home/someone/secret-project"))

		require.Len(t, rec.events, 1)
		want := allowed(baseEventFields, clientEventFields, errorEventFields, containerEventFields)
		assert.Equal(t, want, fields(rec.events[0]["event"]))
		assert.Equal(t, allowed(userFields), fields(rec.events[0]["user"]))
	})
}

func TestWorkspaceGaugeCarriesOnlyTheAllowedFields(t *testing.T) {
	collector, rec := newRecorder(t)
	collector.RecordWorkspaceGauge(3)

	require.Len(t, rec.events, 1)
	assert.Equal(t, allowed(gaugeEventFields), fields(rec.events[0]["event"]))
	assert.Equal(t, allowed(userFields), fields(rec.events[0]["user"]))
}

func TestEventIDsAndErrorsAreNotSentRaw(t *testing.T) {
	collector, rec := newRecorder(t)
	t.Setenv(config.EnvWorkspaceUID, "workspace-uid-for-test")
	secret := "failed to open /home/someone/secret-project"
	collector.RecordCLI(errors.New(secret))

	require.Len(t, rec.events, 1)
	event := rec.events[0]["event"]
	assert.Equal(
		t,
		hashScopedID("distinct-id-for-test", "workspace-uid-for-test"),
		event["workspace_id"],
	)
	assert.NotContains(t, event["workspace_id"], "workspace-uid")
	assert.NotContains(t, event["error_code"], "secret-project")
	assert.NotEqual(t, secret, event["error_code"])
	assert.Equal(t, "distinct-id-for-test", event[analytics.KeyMachineID])
}

func TestCLIEventReportsTimingAndFailedStepFromFixedLists(t *testing.T) {
	collector, rec := newRecorder(t)
	collector.metrics = newMetrics()
	activeMetrics.Store(collector.metrics)
	status.Observe(collector.metrics)
	t.Cleanup(func() {
		activeMetrics.Store(nil)
		status.Observe(nil)
	})
	reporter, err := status.NewCLIReporter(status.CLIOptions{
		Format: plainCommand, Out: io.Discard, NoStatus: true,
	})
	require.NoError(t, err)

	secret := errors.New("failed to open /home/someone/secret-project")
	runErr := status.Run(t.Context(), reporter, status.Operation{
		Phase: status.PhaseStartingContainer, Step: "secret-step",
	}, func(ctx context.Context) error {
		return status.Run(ctx, reporter, status.Operation{Phase: status.PhaseBuildingImage},
			func(context.Context) error { return secret })
	})
	reporter.Report(status.Event{Phase: "/home/someone", State: status.StateFailed})
	RecordProviderOperation(ProviderKindMachine, "start", 2*time.Second)
	RecordProviderOperation(ProviderKindMachine, "start", time.Second)
	RecordProviderOperation(ProviderKindProxy, "/home/someone", time.Second)
	collector.RecordCLI(runErr)

	require.Len(t, rec.events, 1)
	event := rec.events[0]["event"]
	assert.Equal(t, allowed(baseEventFields, errorEventFields, timingEventFields), fields(event))
	assert.Equal(t, "building_image", event["failed_step"])
	steps, ok := event["step_durations_ms"].(map[string]int64)
	require.True(t, ok)
	assert.Equal(
		t,
		[]string{"building_image", "starting_container"},
		slices.Sorted(maps.Keys(steps)),
	)
	assert.Equal(t, []map[string]any{
		{"kind": "machine", "operation": "start", countField: 2, durationField: int64(3000)},
		{"kind": "proxy", "operation": "other", countField: 1, durationField: int64(1000)},
	}, event["provider_operations"])
	assert.NotContains(t, fmt.Sprint(event), "secret")
}

func TestRecoveredStepIsNotReportedAsFailed(t *testing.T) {
	m := newMetrics()
	m.Report(status.Event{
		OperationID: "a", Phase: status.PhaseStartingContainer, State: status.StateStarted,
	})
	m.Report(status.Event{
		OperationID: "b", ParentOperationID: "a",
		Phase: status.PhaseBuildingImage, State: status.StateFailed,
	})
	m.Report(status.Event{
		OperationID: "a", Phase: status.PhaseStartingContainer, State: status.StateSucceeded,
	})

	properties := map[string]any{}
	m.addTo(properties, errors.New("boom"))
	assert.NotContains(t, properties, "failed_step")
}
