package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/internal/resume"
	"github.com/devsy-org/devsy/internal/tunnel"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

const (
	envSSHResume       = "DEVSY_SSH_RESUME"
	envSSHSessionGrace = "DEVSY_SSH_SESSION_GRACE"

	resumeBannerLimit    = 64
	resumeReattachLimit  = 20 * time.Second
	resumeTeardownLimit  = 5 * time.Second
	resumeOutcomeLimit   = 15 * time.Second
	resumeRetryFirst     = time.Second
	resumeRetryCap       = 5 * time.Second
	resumeDefaultGiveUp  = time.Hour
	resumeSessionIDBytes = 16
	resumeCloseLimit     = 2 * time.Second
	signalExitBase       = 128
)

var errResumeUnsupported = errors.New("the workspace agent cannot resume sessions")

type stdioResume struct {
	id     string
	stream *resume.Stream
	stdin  io.Reader
	stdout io.Writer

	base   func() context.Context
	start  func()
	done   chan struct{}
	result error

	mu      sync.Mutex
	started bool
	legacy  bool
	gone    bool
}

type attemptState struct {
	attached chan struct{}
	detached chan struct{}

	attachedOnce sync.Once
	detachedOnce sync.Once
}

func newAttemptState() *attemptState {
	return &attemptState{attached: make(chan struct{}), detached: make(chan struct{})}
}

func (a *attemptState) markAttached() { a.attachedOnce.Do(func() { close(a.attached) }) }

func (a *attemptState) markDetached() { a.detachedOnce.Do(func() { close(a.detached) }) }

type attemptKey struct{}

func withAttempt(ctx context.Context, attempt *attemptState) context.Context {
	return context.WithValue(ctx, attemptKey{}, attempt)
}

func attemptFrom(ctx context.Context) *attemptState {
	if attempt, ok := ctx.Value(attemptKey{}).(*attemptState); ok {
		return attempt
	}
	return newAttemptState()
}

func resumeEnabled() bool {
	switch strings.ToLower(os.Getenv(envSSHResume)) {
	case "0", "false", "off", "no":
		return false
	}
	return true
}

func resumeGiveUp() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(envSSHSessionGrace)); err == nil && d > 0 {
		return d
	}
	return resumeDefaultGiveUp
}

func newStdioResume(stdin io.Reader, stdout io.Writer) (*stdioResume, error) {
	raw := make([]byte, resumeSessionIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("create session id: %w", err)
	}
	return &stdioResume{
		id: hex.EncodeToString(raw),
		stream: resume.NewStream(resume.Options{
			PingInterval: resume.DefaultPingInterval,
			OnResume:     logReconnect,
		}),
		done:   make(chan struct{}),
		stdin:  stdin,
		stdout: stdout,
	}, nil
}

func (r *stdioResume) state() (started, legacy, gone bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started, r.legacy, r.gone
}

func (r *stdioResume) sessionOptions(opts tunnel.ServerCommandOptions) tunnel.ServerCommandOptions {
	started, _, _ := r.state()
	opts.Session = r.id
	opts.SessionNew = !started
	return opts
}

type resumeTransport struct {
	io.Reader
	io.Writer

	close func()
}

func (t *resumeTransport) Close() error {
	t.close()
	return nil
}

func (r *stdioResume) serve(ctx context.Context, run devssh.RunOptions) error {
	attempt := attemptFrom(ctx)
	defer attempt.markDetached()

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	run.Stdin = inReader
	run.Stdout = outWriter
	closeAll := func() {
		cancel()
		_ = inWriter.Close()
		_ = outReader.Close()
		_ = inReader.Close()
		_ = outWriter.Close()
	}
	defer closeAll()
	stopClose := context.AfterFunc(ctx, closeAll)
	defer stopClose()
	go func() {
		err := devssh.Run(sessionCtx, run)
		_ = outWriter.CloseWithError(errors.Join(io.EOF, err))
	}()

	banner, err := readResumeBanner(outReader)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return r.bannerFailed(err)
	}
	if banner != resume.BannerReady {
		return r.sessionGone()
	}
	r.markAttached(attempt)
	return r.stream.Attach(&resumeTransport{Reader: outReader, Writer: inWriter, close: closeAll})
}

func (r *stdioResume) bannerFailed(err error) error {
	started, _, _ := r.state()
	if started {
		return fmt.Errorf("%w: %w", resume.ErrTransportLost, err)
	}
	return errResumeUnsupported
}

func (r *stdioResume) sessionGone() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.started {
		return errResumeUnsupported
	}
	r.gone = true
	return clierr.ErrConnectionLost
}

func (r *stdioResume) markAttached(attempt *attemptState) {
	r.mu.Lock()
	first := !r.started
	r.started = true
	r.mu.Unlock()
	if first {
		go r.runStart()
	}
	attempt.markAttached()
}

func (r *stdioResume) runStart() {
	defer close(r.done)
	r.start()
}

func (r *stdioResume) setStart(start func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.start == nil {
		r.start = start
	}
}

func (r *stdioResume) outcome() error {
	select {
	case <-r.done:
	case <-time.After(resumeOutcomeLimit):
		return clierr.ErrConnectionLost
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result
}

func (r *stdioResume) finish(err error) {
	r.mu.Lock()
	r.result = err
	r.mu.Unlock()
	_ = r.stream.Close()
}

func (r *stdioResume) pump() {
	go func() {
		_, _ = io.Copy(r.stream, r.stdin)
		_ = r.stream.Close()
	}()
	_, _ = io.Copy(r.stdout, r.stream)
}

func (r *stdioResume) markLegacy(attempt *attemptState) {
	r.mu.Lock()
	r.legacy = true
	r.mu.Unlock()
	attempt.markAttached()
}

func logReconnect(count uint64) {
	if count > 1 {
		log.Infof("Reconnected to the workspace")
	}
}

func readResumeBanner(reader io.Reader) (string, error) {
	var line []byte
	one := make([]byte, 1)
	for len(line) < resumeBannerLimit {
		if _, err := io.ReadFull(reader, one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return strings.TrimRight(string(line), "\r"), nil
		}
		line = append(line, one[0])
	}
	return "", errors.New("no session banner")
}

func (cmd *SSHCmd) runStdioTunnel(
	ctx context.Context,
	containerClient *ssh.Client,
	server tunnel.ServerCommandOptions,
	run devssh.RunOptions,
) error {
	run.Client = containerClient
	if cmd.resume != nil {
		resumable := run
		resumable.Command = tunnel.BuildSSHServerCommand(cmd.resume.sessionOptions(server))
		err := cmd.resume.serve(ctx, resumable)
		if !errors.Is(err, errResumeUnsupported) {
			return err
		}
		log.Debugf("workspace agent does not resume sessions, using a plain connection")
		cmd.resume.markLegacy(attemptFrom(ctx))
	}
	cmd.watchStdioConnection(ctx, containerClient)
	run.Command = tunnel.BuildSSHServerCommand(server)
	run.Stdin = os.Stdin
	run.Stdout = os.Stdout
	return devssh.Run(ctx, run)
}

func (cmd *SSHCmd) runResumable(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	session, err := newStdioResume(os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	session.base = func() context.Context { return ctx }
	cmd.resume = session
	if cmd.Stdio {
		session.start = session.pump
	}
	stopSignals := closeSessionOnSignal(session.stream, cmd.restoreLostTerminal, cmd.exitFunc())
	defer stopSignals()
	stopFail := context.AfterFunc(ctx, func() { session.stream.Fail(context.Cause(ctx)) })
	defer stopFail()
	retry := resumeRetry{giveUp: resumeGiveUp(), delay: resumeRetryFirst}
	for {
		attached, err := cmd.resumeAttempt(ctx, devsyConfig, client)
		if done, result := cmd.resumeVerdict(ctx, err); done {
			return result
		}
		log.Debugf("reconnect attempt ended: %v", err)
		cmd.NoStart = true
		if attached || retry.lostAt.IsZero() {
			retry.lost()
		}
		if err := retry.wait(ctx); err != nil {
			cmd.restoreLostTerminal()
			return err
		}
	}
}

type resumeRetry struct {
	giveUp time.Duration
	delay  time.Duration
	lostAt time.Time
}

func (r *resumeRetry) lost() {
	r.lostAt = time.Now()
	r.delay = resumeRetryFirst
	log.Warnf("Lost the connection to the workspace. Reconnecting, the session is kept.")
}

func (r *resumeRetry) wait(ctx context.Context) error {
	if time.Since(r.lostAt) > r.giveUp {
		log.Errorf("Could not reconnect to the workspace within %s.", r.giveUp)
		return clierr.ErrConnectionLost
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(r.delay):
	}
	r.delay = min(r.delay*2, resumeRetryCap)
	return nil
}

func (cmd *SSHCmd) resumeVerdict(ctx context.Context, err error) (done bool, result error) {
	session := cmd.resume
	started, legacy, gone := session.state()
	switch {
	case legacy || !started:
		return true, err
	case ctx.Err() != nil:
		return true, ctx.Err()
	case session.stream.Finished():
		return true, session.outcome()
	case gone || errors.Is(err, clierr.ErrWorkspaceNotRunning):
		cmd.restoreLostTerminal()
		log.Errorf("The session in the workspace has ended, so it cannot be resumed. " +
			"Connect again to start a new one.")
		return true, clierr.ErrConnectionLost
	}
	return false, nil
}

func (cmd *SSHCmd) resumeAttempt(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (bool, error) {
	before := cmd.resume.stream.Resumes()
	resumed := func() bool { return cmd.resume.stream.Resumes() > before }
	attempt := newAttemptState()
	attached, detached := attempt.attached, attempt.detached
	started, _, _ := cmd.resume.state()
	attemptCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	own := *cmd
	own.dropConnection = cancel

	result := make(chan error, 1)
	go func() { result <- own.run(withAttempt(attemptCtx, attempt), devsyConfig, client) }()

	var limit <-chan time.Time
	if started {
		timer := time.NewTimer(resumeReattachLimit)
		defer timer.Stop()
		limit = timer.C
	}
	select {
	case err := <-result:
		return resumed(), err
	case <-limit:
		cancel(resume.ErrTransportLost)
		return false, waitAttempt(result, resume.ErrTransportLost)
	case <-attached:
	}
	select {
	case err := <-result:
		return resumed(), err
	case <-detached:
		if legacy := cmd.resumeIsLegacy(); legacy {
			return true, <-result
		}
		cancel(resume.ErrTransportLost)
		return resumed(), waitAttempt(result, resume.ErrTransportLost)
	}
}

func (cmd *SSHCmd) resumeIsLegacy() bool {
	_, legacy, _ := cmd.resume.state()
	return legacy
}

func wasClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func waitAttempt(result <-chan error, fallback error) error {
	select {
	case err := <-result:
		return err
	case <-time.After(resumeTeardownLimit):
		return fallback
	}
}

func (cmd *SSHCmd) restoreLostTerminal() {
	if cmd.restoreTerminal != nil {
		cmd.restoreTerminal()
	}
}

func (cmd *SSHCmd) exitFunc() func(int) {
	if cmd.exit != nil {
		return cmd.exit
	}
	return os.Exit
}

func closeSessionOnSignal(stream *resume.Stream, restore func(), exit func(int)) func() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, sessionEndSignals()...)
	done := make(chan struct{})
	interrupted := make(chan struct{})
	handled := make(chan struct{})
	go func() {
		var received os.Signal
		select {
		case <-done:
			return
		case received = <-signals:
		}
		close(interrupted)
		defer close(handled)
		_ = stream.Close()
		deadline := time.Now().Add(resumeCloseLimit)
		for !stream.RemoteClosed() && stream.DetachedFor() == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		restore()
		exit(signalExitCode(received))
	}()
	return func() {
		signal.Stop(signals)
		close(done)
		select {
		case <-interrupted:
			<-handled
		default:
		}
	}
}

func signalExitCode(received os.Signal) int {
	if number, ok := received.(syscall.Signal); ok {
		return signalExitBase + int(number)
	}
	return exitcode.Failure
}
