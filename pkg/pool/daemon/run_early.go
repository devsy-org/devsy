package daemon

import (
	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

type earlyResult struct {
	history   *history
	sendPatch func()
	exit      func(session.Session) frame
	result    *provider.ExecResult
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
		e.history.output("stdout", e.result.Stdout)
		e.history.output("stderr", e.result.Stderr)
		e.sendPatch()
		e.history.add(e.exit(cur))
	}
}
