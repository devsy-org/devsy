// Package vsockforward holds the hidden command that runs inside a limited
// sandbox and carries its loopback proxy port to the computer.
package vsockforward

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/internal/detach"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/netlimit/vm"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
)

const startTimeout = 5 * time.Second

func NewCommand() *cobra.Command {
	var port uint32
	var background bool
	cmd := &cobra.Command{
		Use:               "vsock-forward",
		Short:             "Carry a loopback port to the computer",
		Hidden:            true,
		Args:              cobra.NoArgs,
		SilenceUsage:      true,
		Annotations:       telemetry.NoTelemetryAnnotation(),
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			if background {
				return start(cmd.Context(), port)
			}
			return serve(cmd.Context(), port)
		},
	}
	cmd.Flags().Uint32Var(&port, "port", netlimit.SandboxPort, "loopback and vsock port")
	cmd.Flags().BoolVar(&background, "background", false, "keep running after this command")
	return cmd
}

func address(port uint32) string {
	return net.JoinHostPort("127.0.0.1", strconv.FormatUint(uint64(port), 10))
}

func serve(ctx context.Context, port uint32) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address(port))
	if errors.Is(err, syscall.EADDRINUSE) && forwarding(ctx, port) {
		return nil
	}
	if err != nil {
		return err
	}
	marker, err := (&net.ListenConfig{}).Listen(ctx, "unix", ownerSocket(port))
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	defer func() { _ = marker.Close() }()
	go acknowledge(marker)
	return vm.Forward(ctx, listener, port)
}

// ownerSocket is an abstract socket that only a running forwarder listens on,
// so that another program holding the port is not taken for one.
func ownerSocket(port uint32) string {
	return "@devsy-vsock-forward-" + strconv.FormatUint(uint64(port), 10)
}

func acknowledge(marker net.Listener) {
	for {
		conn, err := marker.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

func forwarding(ctx context.Context, port uint32) bool {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", ownerSocket(port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func start(ctx context.Context, port uint32) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := detach.StartOutsideJob(func() *exec.Cmd {
		// #nosec G204 -- this binary with fixed arguments
		return exec.CommandContext(context.WithoutCancel(ctx), self, "internal",
			"vsock-forward", "--port", strconv.FormatUint(uint64(port), 10))
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for !forwarding(ctx, port) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("the forwarder did not start, is port %d taken?", port)
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}
