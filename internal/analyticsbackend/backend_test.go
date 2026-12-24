package analyticsbackend

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestBackend(t *testing.T, url string, timeout time.Duration) *backend {
	t.Helper()
	b, err := newBackend(url, Options{Key: "test-key", ShutdownTimeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func send(t *testing.T, b Backend) {
	t.Helper()
	err := b.Send(Event{
		DistinctID: "machine",
		Name:       "devsy_cli",
		Properties: map[string]any{"command": "up"},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func closeWithin(b Backend, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return b.Close(ctx)
}

func TestClose_DeliversQueuedEvents(t *testing.T) {
	var batches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		batches.Add(1)
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	t.Cleanup(srv.Close)

	b := newTestBackend(t, srv.URL, 5*time.Second)
	send(t, b)
	if err := closeWithin(b, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := batches.Load(); got != 1 {
		t.Fatalf("batches delivered = %d, want 1", got)
	}
	if err := closeWithin(b, time.Second); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestClose_CancelsHungUploadAtDeadline(t *testing.T) {
	cancelled := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	const timeout = 200 * time.Millisecond
	b := newTestBackend(t, srv.URL, timeout)
	send(t, b)

	start := time.Now()
	err := closeWithin(b, timeout)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Close took %s with a %s timeout", elapsed, timeout)
	}
	if err == nil {
		t.Fatal("Close reported success for a hung upload")
	}

	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight upload was not cancelled after the deadline")
	}
}

func TestScrubRemovesTheServiceName(t *testing.T) {
	for _, message := range []string{
		`Post "https://us.i.posthog.com/batch/": context deadline exceeded`,
		"posthog: queue full",
		"PostHog-go: lookup us.i.posthog.com: no such host",
	} {
		if got := scrub(message); strings.Contains(strings.ToLower(got), "posthog") {
			t.Errorf("scrub(%q) = %q", message, got)
		}
	}
}
