package workspacelogs

import (
	"bytes"
	"path/filepath"
)

type HookFailure struct {
	RunID        string `json:"runId"`
	InvocationID string `json:"invocationId"`
	Hook         string `json:"hook"`
	ExitCode     *int   `json:"exitCode,omitempty"`
}

var invocationMarker = []byte(`"kind":"` + string(KindInvocation) + `"`)

func (s *Store) LatestHookFailures(contextName string, uids []string) map[string]HookFailure {
	wanted := make(map[string]bool, len(uids))
	for _, uid := range uids {
		wanted[uid] = uid != ""
	}
	failures := map[string]HookFailure{}
	for _, run := range s.loadRuns() {
		m := run.manifest
		if m.Command == "build" || m.Context != contextName || m.WorkspaceUID == nil ||
			!wanted[*m.WorkspaceUID] {
			continue
		}
		wanted[*m.WorkspaceUID] = false
		if failure, ok := s.firstHookFailure(m); ok {
			failures[*m.WorkspaceUID] = failure
		}
	}

	return failures
}

func (s *Store) firstHookFailure(m *RunManifest) (HookFailure, bool) {
	fold := &stateFold{
		state:  map[string]InvocationState{},
		latest: map[string]transitionMark{},
	}
	hooks := map[string]string{}
	exitCodes := map[string]*int{}
	for _, p := range m.Producers {
		s.eachInvocation(m.RunID, p.ProducerID, func(rec *Record) {
			fold.add(p.ProducerID, rec)
			if rec.Hook != "" {
				hooks[rec.InvocationID] = rec.Hook
			}
			if rec.ExitCode != nil {
				exitCodes[rec.InvocationID] = rec.ExitCode
			}
		})
	}
	for _, id := range fold.order {
		if fold.state[id] == InvocationFailed && hooks[id] != "" {
			return HookFailure{
				RunID: m.RunID, InvocationID: id, Hook: hooks[id], ExitCode: exitCodes[id],
			}, true
		}
	}

	return HookFailure{}, false
}

func (s *Store) eachInvocation(runID, producerID string, fn func(*Record)) {
	dir, err := s.producerDir(runID, producerID)
	if err != nil {
		return
	}
	segs, err := listSegments(dir)
	if err != nil {
		return
	}
	for _, seg := range segs {
		_ = scanLines(filepath.Join(dir, seg.name), func(line []byte) bool {
			if bytes.Contains(line, invocationMarker) {
				if rec := decodeLine(line); rec != nil && rec.Kind == KindInvocation {
					fn(rec)
				}
			}

			return true
		})
	}
}
