package vm

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/detach"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

const (
	startTimeout = 10 * time.Second
	stopTimeout  = 5 * time.Second
	pollInterval = 50 * time.Millisecond
	markerFile   = "proxy.run"
	// macOS allows the fewest bytes in a Unix socket path.
	maxSocketPath = 103
)

// Host manages the proxy process of one workspace.
type Host struct {
	// Dir holds the marker and the log of refused connections.
	Dir string
	// Socket is where the sandbox connects.
	Socket string
	// Command builds the process that serves a Config read from stdin.
	Command func(context.Context) (*exec.Cmd, error)
}

// SocketPath is short enough for a Unix socket whatever the workspace is called.
func SocketPath(runDir, uid string) string {
	sum := sha256.Sum256([]byte(uid))
	return filepath.Join(runDir, hex.EncodeToString(sum[:6])+".sock")
}

// SelfCommand runs this binary as the proxy process.
func SelfCommand(ctx context.Context) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// #nosec G204 -- this binary with fixed arguments
	return exec.CommandContext(context.WithoutCancel(ctx), self, "internal", "limit-proxy"), nil
}

// Start replaces any running proxy of this workspace with one for these rules.
func (h Host) Start(
	ctx context.Context,
	allow []poolconfig.AllowRule,
	routes []egress.Route,
) error {
	if len(h.Socket) > maxSocketPath {
		return fmt.Errorf("%s is too long for a Unix socket, set DEVSY_HOME to a shorter path",
			h.Socket)
	}
	if err := h.Stop(ctx); err != nil {
		return err
	}
	generation := make([]byte, 16)
	if _, err := rand.Read(generation); err != nil {
		return err
	}
	cfg := Config{
		Socket: h.Socket, Allow: allow, Routes: routes,
		Log: filepath.Join(h.Dir, logFile), Marker: filepath.Join(h.Dir, markerFile),
		Generation: hex.EncodeToString(generation),
	}
	input, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.Dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(cfg.Marker, []byte(cfg.Generation), 0o600); err != nil {
		return err
	}
	cmd, err := h.start(ctx, input)
	if err != nil {
		return fmt.Errorf("start the network proxy: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return h.await(ctx, exited)
}

// Shutdown ends a proxy when its marker went away with the workspace folder.
func (h Host) Shutdown(ctx context.Context) error {
	deadline := time.After(stopTimeout)
	for h.Running(ctx) {
		select {
		case <-deadline:
			return errors.New("the network proxy did not stop")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
	return h.removeSocket()
}

// Running reports whether something answers on the socket.
func (h Host) Running(ctx context.Context) bool {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Stop ends the proxy and succeeds when none is running.
func (h Host) Stop(ctx context.Context) error {
	err := os.Remove(filepath.Join(h.Dir, markerFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	deadline := time.After(stopTimeout)
	for h.Running(ctx) {
		select {
		case <-deadline:
			return errors.New("the previous network proxy did not stop")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
	return h.removeSocket()
}

// Log returns what the proxy refused.
func (h Host) Log() ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(h.Dir, logFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (h Host) start(ctx context.Context, input []byte) (*exec.Cmd, error) {
	var prepare error
	cmd, err := detach.StartOutsideJob(func() *exec.Cmd {
		var cmd *exec.Cmd
		cmd, prepare = h.Command(ctx)
		if prepare != nil {
			return &exec.Cmd{Err: prepare}
		}
		cmd.Stdin = bytes.NewReader(input)
		return cmd
	})
	return cmd, errors.Join(prepare, err)
}

func (h Host) await(ctx context.Context, exited <-chan error) error {
	deadline := time.After(startTimeout)
	for !h.Running(ctx) {
		select {
		case err := <-exited:
			return fmt.Errorf("the network proxy stopped while starting: %w", err)
		case <-deadline:
			return errors.Join(errors.New("the network proxy did not start"), h.Stop(ctx))
		case <-ctx.Done():
			return errors.Join(ctx.Err(), h.Stop(context.WithoutCancel(ctx)))
		case <-time.After(pollInterval):
		}
	}
	return nil
}

func (h Host) removeSocket() error {
	err := os.Remove(h.Socket)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
