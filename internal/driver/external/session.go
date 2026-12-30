package external

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/pkg/log"
	sdkplugin "github.com/devsy-org/devsy/runtime-sdk/plugin"
	"github.com/devsy-org/devsy/runtime-sdk/runtimev1"
	"github.com/devsy-org/devsy/runtime-sdk/supervisor"
	"github.com/hashicorp/go-hclog"
	hplugin "github.com/hashicorp/go-plugin"
	"github.com/hashicorp/go-plugin/runner"
)

func (h *Host) call(
	ctx context.Context,
	operation string,
	rpc func(runtimev1.RuntimeDriverClient) error,
) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	binary, err := h.executable()
	if err != nil {
		return fmt.Errorf("external runtime %s: %w", operation, err)
	}
	// Normalize after owned cleanup so caller deadlines win over transport
	// cancellation reported just before the local context timer fires.
	defer func() { err = h.operationError(ctx, operation, err) }()
	output := log.Writer(log.LevelDebug)
	diagnostic := &diagnosticWriter{
		writer: output,
		stream: secretmask.NewStreamingRedactor(h.redactor),
	}
	defer func() { diagnostic.close(); _ = output.Close() }()
	client := h.newPluginClient(ctx, binary, diagnostic)
	defer client.Kill()
	started := time.Now()
	transport, err := client.Client()
	if err != nil {
		return err
	}
	instance, err := transport.Dispense(sdkplugin.Name)
	if err != nil {
		return err
	}
	runtimeClient, ok := instance.(runtimev1.RuntimeDriverClient)
	if !ok {
		return errors.New("invalid gRPC client")
	}
	log.Debugf("External runtime %s startup completed in %s", operation, time.Since(started))
	called := time.Now()
	defer func() {
		telemetry.RecordProviderOperation(
			telemetry.ProviderKindExternal,
			operation,
			time.Since(called),
		)
	}()
	return rpc(runtimeClient)
}

// go-plugin holds its client lock throughout handshake, so Client.Kill cannot
// interrupt that phase. Cancel the leased runner directly instead.
type contextRunner struct {
	runner.Runner
	caller context.Context
}

func (r *contextRunner) Start(ctx context.Context) error {
	bounded, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.caller, cancel)
	defer stop()
	defer cancel()
	if err := r.Runner.Start(bounded); err != nil {
		return err
	}
	stopOwnership := context.AfterFunc(r.caller, func() { _ = r.Kill(context.Background()) })
	// #nosec G118 -- Reaping must outlive caller cancellation; the lease is closed by the callback.
	go func() { _ = r.Wait(context.Background()); stopOwnership() }()
	return nil
}

type diagnosticWriter struct {
	mu     sync.Mutex
	writer io.Writer
	stream *secretmask.StreamingRedactor
}

func (w *diagnosticWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	text := w.stream.RedactChunk(string(data))
	_, err := io.WriteString(w.writer, text)
	return len(data), err
}

func (w *diagnosticWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = io.WriteString(w.writer, w.stream.Flush())
}

func (h *Host) newPluginClient(
	ctx context.Context,
	binary string,
	diagnostic *diagnosticWriter,
) *hplugin.Client {
	owned := supervisor.Runner(supervisor.Options{
		SupervisorBinary: h.supervisorBinary, SupervisorArgs: h.supervisorArgs,
		RuntimeBinary: binary, Args: h.config.External.Args,
		Env: append(slices.Clone(h.environment), h.config.External.Binary+"="+binary),
	})
	// Routine helper lifecycle diagnostics belong at trace; runtime stderr is
	// preserved independently below, including unstructured backend failures.
	frameworkLogLevel := hclog.Warn
	if log.LevelString() == log.LevelTraceName {
		frameworkLogLevel = hclog.Trace
	}
	return hplugin.NewClient(&hplugin.ClientConfig{
		HandshakeConfig: sdkplugin.Handshake(),
		VersionedPlugins: map[int]hplugin.PluginSet{
			sdkplugin.ProtocolVersion: sdkplugin.ClientPlugins(),
		},
		AllowedProtocols: []hplugin.Protocol{hplugin.ProtocolGRPC},
		StartTimeout:     h.timeout,
		Logger: hclog.New(&hclog.LoggerOptions{
			Output: diagnostic, Level: frameworkLogLevel,
		}),
		Stderr: diagnostic,
		RunnerFunc: func(logger hclog.Logger, command *exec.Cmd, socketDir string) (runner.Runner, error) {
			process, err := owned(logger, command, socketDir)
			if err != nil {
				return nil, err
			}
			return &contextRunner{Runner: process, caller: ctx}, nil
		},
	})
}
