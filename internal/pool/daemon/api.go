package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"time"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	requestTimeout = 10 * time.Second
	writeTimeout   = 5 * time.Second
	frameError     = "error"
)

type socketAPI struct {
	store   *session.Store
	peerUID func(net.Conn) (int64, error)
	runs    *runService
}

type frame struct {
	Type      string            `json:"type"`
	Code      any               `json:"code,omitempty"`
	Message   string            `json:"message,omitempty"`
	Record    *session.Session  `json:"record,omitempty"`
	Sessions  []session.Session `json:"sessions,omitzero"`
	Truncated bool              `json:"truncated,omitempty"`
	Session   string            `json:"session,omitempty"`
	Key       string            `json:"request_id,omitempty"`
	State     session.State     `json:"state,omitempty"`
	Existing  *bool             `json:"existing,omitempty"`
	Data      []byte            `json:"data,omitempty"`
	Duration  *int64            `json:"duration_ms,omitempty"`
	Reason    string            `json:"end_reason,omitempty"`
	Audit     string            `json:"audit,omitempty"`
}

func invalidFrame(message string) frame {
	return frame{Type: frameError, Code: "invalid_request", Message: message}
}

func (s socketAPI) handle(ctx context.Context, conn net.Conn, _ *engine.Engine) {
	defer func() { _ = conn.Close() }()
	uid, err := s.peerUID(conn)
	if err != nil || uid != int64(os.Geteuid()) {
		return
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	send := socketSender(conn, json.NewEncoder(conn))
	defer recoverFrame(send)
	if conn.SetReadDeadline(time.Now().Add(requestTimeout)) != nil {
		return
	}
	input := bufio.NewReaderSize(conn, maxRequestLine+2)
	req, err := readRequest(input)
	if err != nil {
		_ = send(invalidFrame(err.Error()))
		return
	}
	if conn.SetReadDeadline(time.Time{}) == nil {
		if req.Op == opRun || req.Op == opLogs {
			stop()
		}
		s.respond(ctx, req, wirePeer{input, send})
	}
}

func (s socketAPI) respond(ctx context.Context, req request, peer wirePeer) {
	switch req.Op {
	case opRun:
		if s.runs == nil || s.runs.run == nil {
			_ = peer.send(
				frame{
					Type:    frameError,
					Code:    codeUnavailable,
					Message: "runs are not enabled in this build",
				},
			)
			return
		}
		s.runs.serve(ctx, req, peer)
		return
	case opEnd, opLogs:
		if s.runs != nil {
			s.runs.serve(ctx, req, peer)
			return
		}
	}
	_ = peer.send(s.query(req))
}

func socketSender(conn net.Conn, enc *json.Encoder) func(frame) error {
	return func(f frame) error {
		if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return err
		}
		return enc.Encode(f)
	}
}

func recoverFrame(send func(frame) error) {
	if recover() != nil {
		_ = send(internalFrame())
	}
}

func internalFrame() frame {
	return frame{Type: frameError, Code: "internal_error", Message: "pool request failed"}
}
