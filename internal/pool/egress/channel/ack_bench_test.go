//go:build !windows

package channel

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/stretchr/testify/require"
)

type benchSink struct{ allows atomic.Uint64 }

func (*benchSink) Denied(egress.Denial) {}

func (s *benchSink) Allowed(egress.Allow) bool {
	s.allows.Add(1)
	return true
}

func BenchmarkAllowedAck(b *testing.B) {
	sender := connectBenchSender(b)
	var samples []time.Duration
	for b.Loop() {
		start := time.Now()
		ok := sender.Allowed(senderAllow)
		samples = append(samples, time.Since(start))
		if !ok {
			b.Fatal("allow refused")
		}
	}
	slices.Sort(samples)
	b.ReportMetric(float64(samples[len(samples)/2].Nanoseconds()), "p50-ns/op")
	b.ReportMetric(float64(samples[(len(samples)-1)*99/100].Nanoseconds()), "p99-ns/op")
}

func connectBenchSender(b *testing.B) *Sender {
	b.Helper()
	dir, err := os.MkdirTemp("", "eack")
	require.NoError(b, err)
	b.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "a")
	ln, err := Listen(path)
	require.NoError(b, err)
	server, err := NewServer(&benchSink{}, nil)
	require.NoError(b, err)
	ctx, cancel := context.WithCancel(b.Context())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln) }()
	b.Cleanup(func() {
		cancel()
		require.NoError(b, <-done)
	})
	sender, err := NewSender(SenderConfig{Path: path})
	require.NoError(b, err)
	b.Cleanup(sender.Interrupt)
	sender.reconnect(b.Context())
	require.True(b, sender.Healthy())
	return sender
}
