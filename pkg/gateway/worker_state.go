package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
)

const maxWorkerStateBytes = 64 << 10

// WorkerStatus is what the worker last reported about its listener.
type WorkerStatus string

// Worker statuses.
const (
	WorkerStarting   WorkerStatus = "starting"
	WorkerListening  WorkerStatus = "listening"
	WorkerBindFailed WorkerStatus = "bind-failed"
	WorkerStopped    WorkerStatus = "stopped"
)

// WorkerState is the worker's published state. It holds no key material.
type WorkerState struct {
	SchemaVersion     int                `json:"schemaVersion"`
	GatewayID         string             `json:"gatewayId"`
	Process           command.ProcessRef `json:"process"`
	LaunchID          string             `json:"launchId,omitempty"`
	AppliedGeneration uint64             `json:"appliedGeneration"`
	ListenAddress     string             `json:"listenAddress,omitempty"`
	StartedAt         time.Time          `json:"startedAt"`
	Status            WorkerStatus       `json:"status"`
	Error             string             `json:"error,omitempty"`
}

// LoadWorker returns the saved worker state, or nil when there is none.
func (s *Store) LoadWorker() (*WorkerState, error) {
	data, err := readPrivateFile(s.path(workerFileName), maxWorkerStateBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil //nolint:nilnil // no state is a normal answer
	}
	if err != nil {
		return nil, fmt.Errorf("read worker state: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var ws WorkerState
	if err := dec.Decode(&ws); err != nil {
		return nil, fmt.Errorf("decode worker state: %w", err)
	}
	if ws.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("%w: worker state %d", ErrUnsupportedSchema, ws.SchemaVersion)
	}

	return &ws, nil
}

// UpdateWorker is a load-modify-save of the worker state under a lock shared by
// every process that writes it, so the launching CLI and the worker never
// replace each other's fields with a stale copy. fn gets nil when no state is
// saved yet. A state that cannot be read is returned as an error and left
// untouched.
func (s *Store) UpdateWorker(ctx context.Context, fn func(*WorkerState) WorkerState) error {
	unlock, err := lockFile(ctx, s.path(workerLockName), "gateway worker state")
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := s.LoadWorker()
	if err != nil {
		return err
	}

	return s.SaveWorker(fn(cur))
}

// SaveWorker atomically replaces the worker state.
func (s *Store) SaveWorker(ws WorkerState) error {
	ws.SchemaVersion = SchemaVersion
	data, err := json.MarshalIndent(ws, "", "  ")
	if err != nil {
		return fmt.Errorf("encode worker state: %w", err)
	}

	return s.writePrivate(workerFileName, append(data, '\n'))
}
