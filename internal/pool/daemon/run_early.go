package daemon

import (
	"slices"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

type earlyResult struct {
	history   *history
	sendPatch func()
	exit      func(session.Session) frame
	result    *provider.ExecResult
	live      *liveOutput
	sent      bool
}

func (e *earlyResult) finished(result provider.ExecResult) {
	e.result = &result
}

func (e *earlyResult) observe(next engine.RunObserver) engine.RunObserver {
	return func(adm session.Admission, accepted bool) {
		next(adm, accepted)
		cur := adm.Session
		if e.sent || e.result == nil || accepted {
			return
		}
		if cur.State != session.StateReclaiming || !recordedJob(cur) {
			return
		}
		e.sent = true
		e.live.finish(*e.result)
		e.sendPatch()
		e.history.add(e.exit(cur))
	}
}

type liveOutput struct {
	history *history
	used    bool
}

func (l *liveOutput) write(stream string, data []byte) {
	l.used = true
	for chunk := range slices.Chunk(data, maxOutputChunk) {
		l.history.addLive(frame{Type: stream, Data: chunk})
	}
}

func (l *liveOutput) finish(result provider.ExecResult) {
	if l.used {
		return
	}
	l.history.output("stdout", result.Stdout)
	l.history.output("stderr", result.Stderr)
}
