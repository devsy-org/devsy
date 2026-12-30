package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/port"
	"golang.org/x/crypto/ssh"
)

func TestRunPortForwardsStopsOtherMappingsOnError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	failure := errors.New("cannot bind")
	dir := forwardDirection{
		forward: func(ctx context.Context, _ *ssh.Client, mapping port.Mapping, _ time.Duration) error {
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
