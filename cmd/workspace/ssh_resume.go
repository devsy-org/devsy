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
	"time"

	"github.com/devsy-org/devsy/cmd/machine"
	"github.com/devsy-org/devsy/internal/resume"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"github.com/devsy-org/devsy/pkg/tunnel"
	"golang.org/x/crypto/ssh"
)

const (
	envSSHResume       = "DEVSY_SSH_RESUME"
	envSSHSessionGrace = "DEVSY_SSH_SESSION_GRACE"

	resumeBannerLimit    = 64
	resumeReattachLimit  = 20 * time.Second
	resumeTeardownLimit  = 5 * time.Second
	resumeRetryMin       = time.Second
	resumeRetryMax       = 5 * time.Second
	resumeDefaultGiveUp  = time.Hour
	resumeSessionIDBytes = 16
	resumeCloseLimit     = 2 * time.Second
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

	mu       sync.Mutex
	started  bool
	legacy   bool
	gone     bool
	attached chan struct{}
	detached chan struct{}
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
		}),
		done:   make(chan struct{}),
		stdin:  stdin,
		stdout: stdout,
	}, nil
}

func (r *stdioResume) beginAttempt() (attached, detached chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attached = make(chan struct{})
	r.detached = make(chan struct{})
	return r.attached, r.detached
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
	r.mu.Lock()
	detached := r.detached
	r.mu.Unlock()
	defer close(detached)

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
	go func() {
		err := devssh.Run(sessionCtx, run)
		_ = outWriter.CloseWithError(errors.Join(io.EOF, err))
	}()

	banner, err := readResumeBanner(outReader)
	if err != nil {
		return r.bannerFailed(err)
	}
	if banner != resume.BannerReady {
		r.mu.Lock()
		r.gone = true
		r.mu.Unlock()
		return clierr.ErrConnectionLost
	}
	r.markAttached()
	return r.stream.Attach(&resumeTransport{Reader: outReader, Writer: inWriter, close: closeAll})
}

func (r *stdioResume) bannerFailed(err error) error {
	started, _, _ := r.state()
	if started {
		return fmt.Errorf("%w: %w", resume.ErrTransportLost, err)
	}
	return errResumeUnsupported
}

func (r *stdioResume) markAttached() {
	r.mu.Lock()
	first := !r.started
	r.started = true
	attached := r.attached
	r.mu.Unlock()
	if first {
		go r.runStart()
	} else {
		log.Infof("Reconnected to the workspace")
	}
	close(attached)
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
	case <-time.After(resumeTeardownLimit):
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

func (cmd *SSHCmd) runInteractiveResumable(
	ctx context.Context,
	server tunnel.ServerCommandOptions,
	params runInteractiveTunnelSessionParams,
) error {
	session := cmd.resume
	session.setStart(func() {
		session.finish(cmd.runInteractiveOverStream(session, params))
	})
	err := session.serve(ctx, devssh.RunOptions{
		Client:  params.containerClient,
		Command: tunnel.BuildSSHServerCommand(session.sessionOptions(server)),
		Stderr:  params.writer,
		EnvVars: params.envVars,
	})
	if !errors.Is(err, errResumeUnsupported) {
		return err
	}
	log.Debugf("workspace agent does not resume sessions, using a plain connection")
	session.markLegacy()
	return cmd.runInteractiveTunnelSession(ctx, params)
}

func (cmd *SSHCmd) runInteractiveOverStream(
	session *stdioResume,
	params runInteractiveTunnelSessionParams,
) error {
	return machine.StartSSHSession(session.base(), machine.StartSSHSessionOptions{
		User:    cmd.User,
		Command: cmd.Command,
		AgentForwarding: cmd.AgentForwarding &&
			params.devsyConfig.ContextOption(
				config.ContextOptionSSHAgentForwarding,
			) == config.BoolTrue,
		SessionOptions: machine.SSHSessionOptions{
			TermMode:        cmd.TermMode,
			InstallTerminfo: cmd.InstallTerminfo,
			EnvVars:         params.envVars,
		},
		Exec: func(_ context.Context, stdin io.Reader, stdout io.Writer, _ io.Writer) error {
			go func() {
				_, _ = io.Copy(session.stream, stdin)
				_ = session.stream.Close()
			}()
			_, _ = io.Copy(stdout, session.stream)
			return nil
		},
		Stderr: os.Stderr,
	})
}

func (r *stdioResume) pump() {
	go func() {
		_, _ = io.Copy(r.stream, r.stdin)
		_ = r.stream.Close()
	}()
	_, _ = io.Copy(r.stdout, r.stream)
}

func (r *stdioResume) markLegacy() {
	r.mu.Lock()
	r.legacy = true
	attached := r.attached
	r.mu.Unlock()
	close(attached)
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
		cmd.resume.markLegacy()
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
		stopSignals := closeSessionOnSignal(session.stream, cmd.exitFunc())
		defer stopSignals()
	}
	stopFail := context.AfterFunc(ctx, func() { session.stream.Fail(context.Cause(ctx)) })
	defer stopFail()
	retry := resumeRetry{giveUp: resumeGiveUp(), delay: resumeRetryMin}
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
	r.delay = resumeRetryMin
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
	r.delay = min(r.delay*2, resumeRetryMax)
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
	attached, detached := cmd.resume.beginAttempt()
	started, _, _ := cmd.resume.state()
	attemptCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	cmd.dropConnection = cancel

	result := make(chan error, 1)
	go func() { result <- cmd.run(attemptCtx, devsyConfig, client) }()

	var limit <-chan time.Time
	if started {
		timer := time.NewTimer(resumeReattachLimit)
		defer timer.Stop()
		limit = timer.C
	}
	select {
	case err := <-result:
		return wasClosed(attached), err
	case <-limit:
		cancel(resume.ErrTransportLost)
		return false, waitAttempt(result, resume.ErrTransportLost)
	case <-attached:
	}
	select {
	case err := <-result:
		return true, err
	case <-detached:
		if legacy := cmd.resumeIsLegacy(); legacy {
			return true, <-result
		}
		cancel(resume.ErrTransportLost)
		return true, waitAttempt(result, resume.ErrTransportLost)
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

func closeSessionOnSignal(stream *resume.Stream, exit func(int)) func() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, sessionEndSignals()...)
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
			return
		case <-signals:
		}
		_ = stream.Close()
		deadline := time.Now().Add(resumeCloseLimit)
		for !stream.RemoteClosed() && stream.DetachedFor() == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		exit(0)
	}()
	return func() {
		signal.Stop(signals)
		close(done)
	}
}
