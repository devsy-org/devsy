package workspace

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/port"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
	"golang.org/x/crypto/ssh"
)

func TestBackgroundReverseForwardReportsAssignedPort(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.InfoLevel)
	const spec = "127.0.0.1:0:127.0.0.1:3000"
	mapping, err := port.ParsePortSpec(spec)
	require.NoError(t, err)
	var config net.ListenConfig
	listener, err := config.Listen(t.Context(), mapping.Host.Protocol, mapping.Host.Address)
	require.NoError(t, err)
	bound := boundReverseForward{portMapping: spec, mapping: mapping, listener: listener}
	address := listener.Addr().String()
	runReverseForwardInBackground(t.Context(), nil, bound, 10*time.Millisecond)
	want := "Reverse forwarding remote tcp/" + address + " to local tcp/127.0.0.1:3000"
	require.Equal(t, 1, logs.FilterMessage(want).Len())
	_, err = listener.Accept()
	require.ErrorIs(t, err, net.ErrClosed)
}

func TestRunPortForwardsStopsOtherMappingsOnError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	failure := errors.New("cannot bind")
	dir := forwardDirection{
		forward: func(
			ctx context.Context,
			_ *ssh.Client,
			mapping port.Mapping,
			_ time.Duration,
			_ func(net.Addr),
		) error {
			if mapping.Host.Address == "localhost:8000" {
				close(started)
				<-ctx.Done()
				close(stopped)
				return ctx.Err()
			}
			<-started
			return failure
		},
	}
	err := runPortForwards(ctx, nil, portForwardRun{
		portMappings: []string{"8000:8000", "8001:8001"},
		dir:          dir,
	})
	if !errors.Is(err, failure) {
		t.Fatalf("got %v, want %v", err, failure)
	}
	select {
	case <-stopped:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("other mapping remained active after forwarding failed")
	}
}
