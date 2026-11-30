package daemon

import (
	"cmp"
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	opList         = "list"
	maxListRecords = 1000
	opStatus       = "status"
)

func (s socketAPI) query(req request) frame {
	switch req.Op {
	case "ping":
		return frame{Type: "pong"}
	case opStatus:
		return s.status(req)
	case opList:
		sessions, err := s.store.List()
		if err != nil {
			return invalidFrame("session list is unavailable")
		}
		return listFrame(sessions)
	default:
		return invalidFrame("unknown operation")
	}
}

func listFrame(sessions []session.Session) frame {
	slices.SortFunc(sessions, compareListSessions)
	return frame{
		Type: opList, Truncated: len(sessions) > maxListRecords,
		Sessions: append([]session.Session{}, sessions[:min(len(sessions), maxListRecords)]...),
	}
}

func (s socketAPI) status(req request) frame {
	var cur session.Session
	var err error
	switch {
	case req.Session != "" && req.RequestID == "":
		cur, err = s.store.Load(req.Session)
	case req.RequestID != "" && req.Session == "":
		cur, err = s.store.LookupKey(req.RequestID)
	default:
		return invalidFrame("status requires a session or request_id")
	}
	if err != nil {
		return invalidFrame("session is unavailable")
	}
	return frame{Type: opStatus, Record: &cur}
}

func compareListSessions(a, b session.Session) int {
	if activeListState(a.State) != activeListState(b.State) {
		if activeListState(a.State) {
			return -1
		}
		return 1
	}
	if order := b.Created.Compare(a.Created); order != 0 {
		return order
	}
	return cmp.Compare(a.ID, b.ID)
}

func activeListState(state session.State) bool {
	switch state {
	case session.StateQueued,
		session.StateSpawning,
		session.StateReady,
		session.StateBusy,
		session.StateIdle:
		return true
	default:
		return false
	}
}
