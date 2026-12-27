package daemon

import (
	"cmp"
	"errors"
	"slices"

	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	opList         = "list"
	maxListRecords = 1000
	opStatus       = "status"

	unavailableSession = "session is unavailable"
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
			return internalFrame()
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

var errStatusSelector = errors.New("status requires a session or request_id")

func (s socketAPI) status(req request) frame {
	cur, err := s.statusRecord(req)
	switch {
	case errors.Is(err, errStatusSelector):
		return invalidFrame(err.Error())
	case errors.Is(err, session.ErrNotFound), errors.Is(err, session.ErrInvalidKey):
		return invalidFrame(unavailableSession)
	case err != nil:
		return internalFrame()
	}
	return frame{Type: opStatus, Record: &cur}
}

func (s socketAPI) statusRecord(req request) (session.Session, error) {
	switch {
	case req.Session != "" && req.RequestID == "":
		if !session.ValidID(req.Session) {
			return session.Session{}, session.ErrNotFound
		}
		return s.store.Load(req.Session)
	case req.RequestID != "" && req.Session == "":
		return s.store.LookupKey(req.RequestID)
	default:
		return session.Session{}, errStatusSelector
	}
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
