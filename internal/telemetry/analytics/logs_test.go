package analytics

import (
	"slices"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/log"
	"go.uber.org/zap/zapcore"
)

func TestLogsSayDevsyAnalytics(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.DebugLevel)

	prevKey, prevDry := apiKey, Dry
	t.Cleanup(func() { apiKey, Dry = prevKey, prevDry })

	apiKey = ""
	NewClient()

	Dry = true
	(&client{}).RecordEvent(testEvent())

	logBackend("queue full: 3")

	var messages []string
	for _, entry := range logs.All() {
		messages = append(messages, entry.Message)
		if strings.Contains(strings.ToLower(entry.Message), "posthog") {
			t.Errorf("log message names the service: %q", entry.Message)
		}
	}

	for _, want := range []string{
		"Devsy analytics: off, this build is not configured to send",
		"Devsy analytics: queue full: 3",
		"Devsy analytics: event type=devsy_cli machine_id=machine properties=map[command:up]",
	} {
		if !slices.Contains(messages, want) {
			t.Errorf("missing log message %q in %q", want, messages)
		}
	}
}
