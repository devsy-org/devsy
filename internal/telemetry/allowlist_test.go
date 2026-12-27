package telemetry

import (
	"errors"
	"maps"
	"slices"
	"testing"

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
var (
	baseEventFields = []string{
		analytics.KeyType, analytics.KeyMachineID, analytics.KeyTimestamp,
		"command", "version", "desktop", "is_ci", "is_interactive",
	}
	clientEventFields    = []string{"provider", "source_type", "ide"}
	errorEventFields     = []string{"error_code"}
	containerEventFields = []string{"in_container", "workspace_id"}
	gaugeEventFields     = []string{
		analytics.KeyType, analytics.KeyMachineID, analytics.KeyTimestamp,
		"count", "version", "desktop",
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
