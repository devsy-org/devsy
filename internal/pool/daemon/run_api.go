package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/google/uuid"
)

const (
	opRun         = "run"
	frameAccepted = "accepted"
	frameExit     = "exit"
)

type runner interface {
	Run(
		context.Context,
		request,
		engine.RunObserver,
	) (session.Admission, provider.ExecResult, error)
}

type engineRunner struct {
	engine       *engine.Engine
	backend      provider.Provider
	pool         string
	timeout      time.Duration
	spawnTimeout time.Duration
	prepare      func(context.Context, string) (specbuild.Built, error)
	scratch      string

	routes           map[string]egress.Route
	agentCredentials map[string][]string
}

func (r engineRunner) Run(
	ctx context.Context,
	req request,
	observe engine.RunObserver,
) (session.Admission, provider.ExecResult, error) {
	var result provider.ExecResult
	var built specbuild.Built
	job := func(ctx context.Context, id string) (engine.JobResult, error) {
		var err error
		req := req
		req.Agent.Argv = append(built.ExecPrefix(), req.Agent.Argv...)
		req.Agent.Env = routeEnv(req.Agent.Env, r.routesFor(req.AgentName))
		result, err = r.execWithPatch(ctx, id, req, built.WorkspaceFolder())
		if err == nil && req.execDone != nil {
			req.execDone(result)
		}
		return engine.JobResult{ExitCode: &result.ExitCode, TimedOut: result.TimedOut}, err
	}
	if r.prepare == nil {
		adm, err := r.engine.RunObserved(ctx, req.RequestID, job, observe)
		return adm, result, err
	}
	var err error
	built, err = r.prepareWithin(ctx, req.Ref)
	if err != nil {
		return session.Admission{}, result, err
	}
	built = built.WithRoutes(r.routesFor(req.AgentName))
	adm, err := r.engine.RunPrepared(ctx, req.RequestID, job,
		engine.PreparedRun{Built: built, Observe: observe})
	return adm, result, err
}

func (r engineRunner) prepareWithin(ctx context.Context, ref string) (specbuild.Built, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, r.spawnTimeout, engine.ErrSpawnTimeout)
	defer cancel()
	built, err := r.prepare(ctx, ref)
	return built, errors.Join(context.Cause(ctx), err)
}

var errJobTimeout = errors.New("pool job timeout expired")

func (r engineRunner) execWithPatch(
	ctx context.Context,
	id string,
	req request,
	folder string,
) (provider.ExecResult, error) {
	if req.patchDone == nil {
		return r.exec(ctx, id, req)
	}
	job, err := r.startPatch(ctx, id, folder)
	if err != nil && req.Detach {
		req.patchDone(nil, fmt.Errorf("record the starting workspace: %w", err))
		return r.exec(ctx, id, req)
	}
	if err != nil {
		return provider.ExecResult{}, fmt.Errorf("record the starting workspace: %w", err)
	}
	result, err := r.exec(ctx, id, req)
	req.patchDone(job.finish(ctx))
	return result, err
}

func (r engineRunner) exec(
	ctx context.Context,
	id string,
	req request,
) (out provider.ExecResult, err error) {
	job, cancel := context.WithTimeoutCause(ctx, r.timeout, errJobTimeout)
	defer cancel()
	exec := execRequest(req)
	exec.UseContextDeadline = true
	out, err = r.backend.Exec(job, r.pool, id, exec)
	if errors.Is(context.Cause(job), errJobTimeout) {
		out.TimedOut, out.ExitCode, err = true, 0, nil
	}
	return out, err
}

func execRequest(req request) provider.ExecRequest {
	return provider.ExecRequest{
		Argv: req.Agent.Argv, Env: req.Agent.Env, Stdin: req.Stdin, Output: req.output,
		MaxStdout: provider.MaxExecOutputCap, MaxStderr: provider.MaxExecOutputCap,
	}
}

type runService struct {
	owners    atomic.Int32
	followers atomic.Int32
	run       runner
	active    sync.Map
	store     *session.Store
	interrupt func(context.Context, string) (session.Session, error)
	audit     string
	outputs   outputStore
}

func (cfg runtimeConfig) runService(eng *engine.Engine, backend Backend) *runService {
	service := &runService{
		store:     cfg.store,
		interrupt: eng.Interrupt,
		outputs:   outputStore{dir: filepath.Join(cfg.lock.Dir(), outputsName)},
		audit:     cmp.Or(cfg.Pool.Spec.Audit.Dir, filepath.Join(cfg.lock.Dir(), "audit")),
	}
	if cfg.PrepareRun != nil || cfg.SpawnSpec != nil {
		service.run = engineRunner{
			engine:       eng,
			backend:      backend,
			pool:         cfg.lock.Pool(),
			timeout:      cfg.Pool.Spec.Lifecycle.JobTimeout.Duration,
			spawnTimeout: cfg.Pool.Spec.Lifecycle.SpawnTimeout.Duration,
			prepare:      cfg.PrepareRun,
			scratch:      cfg.lock.Dir(),

			routes:           cfg.Routes,
			agentCredentials: agentCredentials(cfg.Pool),
		}
	}
	return service
}

func agentCredentials(pool *poolconfig.Pool) map[string][]string {
	out := make(map[string][]string, len(pool.Spec.Agents))
	for name, agent := range pool.Spec.Agents {
		out[name] = agent.Credentials
	}
	return out
}

type wirePeer struct {
	input io.Reader
	send  func(frame) error
}

func (s *runService) serve(ctx context.Context, req request, peer wirePeer) {
	if req.Op == opRun && req.Detach {
		s.serveDetached(ctx, req, peer.send)
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchDisconnect(peer.input, cancel)
	switch req.Op {
	case opEnd:
		s.end(ctx, req, peer.send)
	case opLogs:
		s.logs(ctx, req, peer.send)
	default:
		s.serveRun(ctx, req, peer.send)
	}
}

func watchDisconnect(input io.Reader, cancel context.CancelFunc) {
	_, _ = io.Copy(io.Discard, input)
	cancel()
}

func (s *runService) waitDelivered(limit time.Duration) {
	if s == nil {
		return
	}
	deadline := time.Now().Add(limit)
	for s.owners.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *runService) serveRun(ctx context.Context, req request, send func(frame) error) {
	s.owners.Add(1)
	defer s.owners.Add(-1)
	if req.RequestID == "" {
		req.RequestID = uuid.NewString()
	}
	job, stopJob := context.WithCancel(ctx)
	defer stopJob()
	proposed := &history{changed: make(chan struct{}), cancel: stopJob}
	value, existing := s.active.LoadOrStore(req.RequestID, proposed)
	h := value.(*history)
	if existing {
		s.followDuplicate(ctx, h, sendExisting(send))
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.execute(job, req, h)
	}()
	offset, finished := h.followFrom(ctx, 0, send)
	stopJob()
	<-done
	if !finished {
		h.flush(offset, send)
	}
}

func (s *runService) execute(ctx context.Context, req request, h *history) {
	terminal := internalFrame()
	defer func() {
		_ = recover()
		if terminal.Type != "" {
			h.add(terminal)
		}
		if req.Detach {
			s.outputs.save(ctx, h)
		}
		s.active.Delete(req.RequestID)
	}()
	terminal = s.runRequest(ctx, req, h)
}

func (s *runService) runRequest(ctx context.Context, req request, h *history) frame {
	cur, err := s.store.LookupKey(req.RequestID)
	if err == nil && hasEnded(cur) {
		h.markReplay()
		progressFrames(req.RequestID, h)(session.Admission{Session: cur, Existing: true}, true)
		return s.exit(cur)
	}
	if err != nil && !errors.Is(err, session.ErrNotFound) {
		return runError(err)
	}
	return s.startRequestedRun(ctx, req, h)
}

func (s *runService) startRequestedRun(ctx context.Context, req request, h *history) frame {
	stdin, err := loadPrompt(req.PromptFile)
	if err != nil {
		return invalidFrame(err.Error())
	}
	req.Stdin = stdin
	req.PromptFile = ""
	if err := provider.CheckExec(execRequest(req)); err != nil {
		return invalidFrame("invalid agent command")
	}
	req.Patch = req.Patch || req.Detach
	sendPatch := collectPatch(&req, h)
	live := &liveOutput{history: h}
	req.output = live.write
	early := &earlyResult{history: h, sendPatch: sendPatch, exit: s.exit, live: live}
	req.execDone = early.finished
	adm, output, err := s.run.Run(ctx, req, early.observe(progressFrames(req.RequestID, h)))
	if early.sent {
		return frame{}
	}
	stopped := errors.Is(err, engine.ErrShuttingDown) && adm.Session.State == session.StateBusy
	if stopped || errors.Is(err, engine.ErrNotEndable) {
		adm.Session = s.recorded(adm.Session)
	}
	if err != nil && !recordedJob(adm.Session) {
		return runError(err)
	}
	if !hasEnded(adm.Session) {
		return frame{Type: frameError, Code: codeUnavailable, Message: "session has not ended"}
	}
	live.finish(output)
	sendPatch()
	terminal := s.exit(adm.Session)
	if stopped {
		terminal.Message = "the pool shut down before the job finished"
	}
	return terminal
}

// recorded returns the stored session after an end request ended it first, so
// the run reports that outcome instead of its own stale copy.
func (s *runService) recorded(cur session.Session) session.Session {
	if stored, err := s.store.Load(cur.ID); err == nil {
		return stored
	}
	return cur
}

func hasEnded(cur session.Session) bool {
	switch cur.State {
	case session.StateFailed, session.StateReclaiming, session.StateOrphaned, session.StateDeleted:
		return true
	default:
		return cur.EndReason != ""
	}
}

func recordedJob(cur session.Session) bool {
	switch cur.EndReason {
	case string(engine.EndCompleted), string(engine.EndJobTimeout),
		string(engine.EndInterrupted), string(engine.EndTTL):
		return true
	default:
		return false
	}
}

func progressFrames(key string, h *history) engine.RunObserver {
	return func(adm session.Admission, accepted bool) {
		f := frame{Type: "state", Session: adm.Session.ID, State: adm.Session.State}
		if accepted {
			f.Type, f.Key, f.Existing = frameAccepted, key, &adm.Existing
		}
		h.add(f)
	}
}

func (s *runService) exit(cur session.Session) frame {
	duration := max(cur.EndedAt.Sub(cur.Created).Milliseconds(), 0)
	cur.EndReason = cmp.Or(cur.EndReason, cur.Reason)
	return frame{
		Type: frameExit, Session: cur.ID, Code: engine.ReplayExitCode(cur),
		Duration: &duration, Reason: cur.EndReason, Audit: s.audit,
	}
}

func runError(err error) frame {
	f := frame{Type: frameError, Code: "spawn_failed", Message: "pool could not complete the run"}
	var refusal *spawnpolicy.Refusal
	switch {
	case errors.Is(err, engine.ErrRunPanic):
		return internalFrame()
	case errors.Is(err, engine.ErrSpawnTimeout):
		f.Code, f.Message, f.Reason = "spawn_timeout", "workspace did not start before its deadline", string(
			engine.EndFailed,
		)
	case errors.Is(err, session.ErrPoolFull):
		f.Code, f.Message = "pool_full", "pool capacity is full"
	case errors.Is(err, engine.ErrShuttingDown):
		f.Code, f.Message = "shutting_down", "pool is shutting down"
	case errors.Is(err, session.ErrInvalidKey), errors.Is(err, session.ErrNotFound):
		return invalidFrame("invalid request or missing session")
	case errors.As(err, &refusal):
		return invalidFrame("workspace configuration refused by spawn policy")
	case isEnforcementError(err):
		f.Code, f.Message = "enforcement_failed", "pool cannot enforce workspace egress"
	}
	return f
}

func isEnforcementError(err error) bool {
	return errors.Is(err, provider.ErrPolicyFailed) ||
		errors.Is(err, provider.ErrEnforcerUnavailable) ||
		errors.Is(err, provider.ErrEgressUnsupported)
}
