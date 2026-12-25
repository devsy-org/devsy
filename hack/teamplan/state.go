package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	statusPending    = "pending"
	statusRunning    = "running"
	statusReady      = "ready"
	statusIntegrated = "integrated"
	statusBlocked    = "blocked"
	statusDropped    = "dropped"
)

type Event struct {
	At     time.Time `json:"at"`
	Task   string    `json:"task,omitempty"`
	Kind   string    `json:"kind"`
	Detail string    `json:"detail,omitempty"`
}

type TaskState struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"`
	SpecHash   string   `json:"specHash"`
	Attempt    int      `json:"attempt"`
	AgentIndex int      `json:"agentIndex"`
	Agent      string   `json:"agent,omitempty"`
	Base       string   `json:"base,omitempty"`
	Commit     string   `json:"commit,omitempty"`
	Feedback   string   `json:"feedback,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Question   string   `json:"question,omitempty"`
	Evidence   string   `json:"evidence,omitempty"`
	Answer     string   `json:"answer,omitempty"`
	Runs       int      `json:"runs"`
	Needs      []string `json:"needs,omitempty"`
}

type Step struct {
	Task string `json:"task"`
	Head string `json:"head"`
}

type Pending struct {
	Candidate string `json:"candidate"`
	Batch     []Step `json:"batch"`
}

type State struct {
	Name        string                `json:"name"`
	Source      string                `json:"source"`
	BaseCommit  string                `json:"baseCommit"`
	Head        string                `json:"head"`
	PlanHash    string                `json:"planHash"`
	Outcome     string                `json:"outcome,omitempty"`
	FinalChecks []Gate                `json:"finalChecks,omitempty"`
	Tasks       map[string]*TaskState `json:"tasks"`
	Order       []string              `json:"order"`
	Queue       []string              `json:"queue,omitempty"`
	Redo        []string              `json:"redo,omitempty"`
	Sequence    []Step                `json:"sequence,omitempty"`
	Integrating *Pending              `json:"integrating,omitempty"`
	Events      []Event               `json:"events"`
	Unstable    int                   `json:"unstable,omitempty"`
	Saves       int                   `json:"saves"`
}

func stateFile(dir string) string { return filepath.Join(dir, "team.json") }

func loadState(dir string) (*State, error) {
	raw, err := os.ReadFile(stateFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *State) save(dir string) error {
	s.Saves++
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := stateFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, stateFile(dir))
}

func (s *State) event(task, kind, detail string) {
	s.Events = append(s.Events, Event{At: time.Now().UTC(), Task: task, Kind: kind, Detail: detail})
}

func (s *State) count(kind string) int {
	n := 0
	for _, e := range s.Events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}
