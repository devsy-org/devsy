package workspacemove

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

const (
	StatePlanned    = "planned"
	StateInProgress = "in-progress"
	StateMoved      = "moved"
	StateAborted    = "aborted"
	StateFinished   = "finished"
	StateUndoing    = "undoing"
	StateFinishing  = "finishing"
)

const (
	LabelMoveID     = "sh.devsy.move.id"
	LabelMoveHelper = "sh.devsy.move.helper"
)

type Step struct {
	Name   string `json:"name"`
	Done   bool   `json:"done"`
	Bytes  int64  `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Proof  string `json:"proof,omitempty"`
}

type MountPlan struct {
	Type        string `json:"type"`
	Source      string `json:"source"`
	Target      string `json:"target"`
	Destination string `json:"destination"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
}

type NetworkAttachment struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
}

type ContainerPlan struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Image       string              `json:"image"`
	MoveImage   string              `json:"moveImage"`
	WasRunning  bool                `json:"wasRunning"`
	HasHealth   bool                `json:"hasHealth,omitempty"`
	Labels      map[string]string   `json:"labels,omitempty"`
	Mounts      []MountPlan         `json:"mounts,omitempty"`
	Networks    []NetworkAttachment `json:"networks,omitempty"`
	NetworkMode string              `json:"networkMode,omitempty"`
	CreateArgs  []string            `json:"createArgs,omitempty"`
	Relabel     map[string]string   `json:"relabel,omitempty"`
	Processes   []string            `json:"processes,omitempty"`
}

type NetworkPlan struct {
	Name     string            `json:"name"`
	Driver   string            `json:"driver"`
	Internal bool              `json:"internal,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
}

type VolumePlan struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

type BindPlan struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type Journal struct {
	ID          string            `json:"id"`
	Selector    string            `json:"selector"`
	Source      Host              `json:"source"`
	Target      Host              `json:"target"`
	HelperImage string            `json:"helperImage"`
	KeepImages  bool              `json:"keepImages,omitempty"`
	Relocate    bool              `json:"relocate,omitempty"`
	SetAside    bool              `json:"setAside,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Fingerprint string            `json:"fingerprint"`
	State       string            `json:"state"`
	StartedAt   time.Time         `json:"startedAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	Containers  []ContainerPlan   `json:"containers"`
	Networks    []NetworkPlan     `json:"networks,omitempty"`
	Volumes     []VolumePlan      `json:"volumes,omitempty"`
	Binds       []BindPlan        `json:"binds,omitempty"`
	NotMoved    []string          `json:"notMoved,omitempty"`
	Steps       []Step            `json:"steps"`
	LastError   string            `json:"lastError,omitempty"`

	path string
}

func LoadJournal(path string) (*Journal, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read move journal: %w", err)
	}
	journal := &Journal{}
	if err := json.Unmarshal(raw, journal); err != nil {
		return nil, fmt.Errorf("parse move journal %s: %w", path, err)
	}
	journal.path = path
	return journal, nil
}

func (j *Journal) Path() string { return j.path }

func (j *Journal) Save() error {
	j.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(j.path), ".journal-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), j.path); err != nil {
		return err
	}
	syncDir(filepath.Dir(j.path))
	return nil
}

func syncDir(dir string) {
	handle, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return
	}
	_ = handle.Sync()
	_ = handle.Close()
}

func (j *Journal) Lock() (func(), error) {
	lock := flock.New(j.path + ".lock")
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, fmt.Errorf("another command is working on move %s", j.ID)
	}
	return func() { _ = lock.Unlock() }, nil
}

func (j *Journal) StepNames() []string {
	names := make([]string, 0, len(j.Steps))
	for _, step := range j.Steps {
		names = append(names, step.Name)
	}
	return names
}

func (j *Journal) step(name string) *Step {
	for i := range j.Steps {
		if j.Steps[i].Name == name {
			return &j.Steps[i]
		}
	}
	j.Steps = append(j.Steps, Step{Name: name})
	return &j.Steps[len(j.Steps)-1]
}
