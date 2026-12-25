package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/pkg/provider"
)

const moveRecordFile = "move-record.json"

type moveSide struct {
	Provider provider.WorkspaceProviderConfig `json:"provider"`
	Machine  provider.WorkspaceMachineConfig  `json:"machine"`
}

type moveRecord struct {
	Before         moveSide     `json:"before"`
	After          moveSide     `json:"after"`
	CreatedMachine string       `json:"createdMachine,omitempty"`
	Compose        *composeMove `json:"compose,omitempty"`
}

func (r *moveRecord) save(dir string) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, moveRecordFile), raw, 0o600)
}

func loadMoveRecord(dir string) (*moveRecord, error) {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, moveRecordFile)))
	if err != nil {
		return nil, fmt.Errorf("read the record of the move: %w", err)
	}
	record := &moveRecord{}
	return record, json.Unmarshal(raw, record)
}

func (job *moveJob) current() moveSide {
	return moveSide{Provider: job.workspace.Provider, Machine: job.workspace.Machine}
}

func (job *moveJob) apply(side moveSide) error {
	job.workspace.Provider, job.workspace.Machine = side.Provider, side.Machine
	return provider.SaveWorkspaceConfig(job.workspace)
}
