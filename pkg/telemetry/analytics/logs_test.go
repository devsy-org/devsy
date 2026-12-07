package analytics

import (
	"slices"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/log"
	"go.uber.org/zap/zapcore"
)

func TestLogsNameTelemetryNotVendor(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.DebugLevel)

	prevKey, prevDry := posthogAPIKey, Dry
	t.Cleanup(func() { posthogAPIKey, Dry = prevKey, prevDry })

	posthogAPIKey = ""
	NewClient()

	Dry = true
	(&client{}).RecordEvent(testEvent())

	quietLogger{}.Warnf("queue full: %d", 3)

	var messages []string
	for _, entry := range logs.All() {
		messages = append(messages, entry.Message)
		lower := strings.ToLower(entry.Message)
		if strings.Contains(lower, "posthog") || strings.Contains(lower, "analytics") {
			t.Errorf("log message names a vendor or old term: %q", entry.Message)
		}
	}

	for _, want := range []string{
		"telemetry disabled: API key not configured",
		"telemetry: queue full: 3",
		"telemetry event: type=devsy_cli machine_id=machine properties=map[command:up]",
	} {
		if !slices.Contains(messages, want) {
			t.Errorf("missing log message %q in %q", want, messages)
		}
	}
}
