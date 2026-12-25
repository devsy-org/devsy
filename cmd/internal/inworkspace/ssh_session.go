package inworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/internal/resume"
	agentd "github.com/devsy-org/devsy/pkg/daemon/agent"
	"github.com/devsy-org/devsy/pkg/log"
	sshserver "github.com/devsy-org/devsy/pkg/ssh/server"
	"github.com/spf13/pflag"
)

const (
	sessionFlag      = "session"
	sessionNewFlag   = "session-new"
	sessionHostFlag  = "session-host"
	sessionGraceFlag = "session-grace"

	envSessionGrace     = "DEVSY_SSH_SESSION_GRACE"
	defaultSessionGrace = time.Hour

	envSessionMaxWaiting     = "DEVSY_SSH_SESSION_MAX_WAITING"
	defaultSessionMaxWaiting = 8

	sessionLockSuffix    = ".lock"
	sessionPIDSuffix     = ".pid"
	sessionWaitingSuffix = ".waiting"
	sessionSocketSuffix  = ".sock"
	sessionFileMode      = 0o600

	sessionStartTimeout  = 10 * time.Second
	sessionSilenceLimit  = 30 * time.Second
	sessionCloseFlush    = 2 * time.Second
	sessionGraceInterval = time.Second
	sessionDirMode       = 0o700
)

var (
	sessionIDPattern = regexp.MustCompile(`^[a-f0-9]{16,64}$`)
	errSessionGrace  = errors.New("nobody reconnected to the session in time")
)

func registerSessionFlags(f *pflag.FlagSet, cmd *sshServerCmd) {
	f.StringVar(&cmd.session, sessionFlag, "",
		"Serve a session that survives a lost connection, by its id (only with --stdio)")
	f.BoolVar(&cmd.sessionNew, sessionNewFlag, false, "Start the session instead of resuming it")
	f.BoolVar(&cmd.sessionHost, sessionHostFlag, false, "Run as the process that keeps the session")
	f.DurationVar(&cmd.sessionGrace, sessionGraceFlag, sessionGraceDefault(),
		"How long a session waits for its client to come back")
	_ = f.MarkHidden(sessionNewFlag)
	_ = f.MarkHidden(sessionHostFlag)
}

func sessionGraceDefault() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(envSessionGrace)); err == nil && d > 0 {
		return d
	}
	return defaultSessionGrace
}

func sessionMaxWaiting() int {
	if n, err := strconv.Atoi(os.Getenv(envSessionMaxWaiting)); err == nil && n >= 0 {
		return n
	}
	return defaultSessionMaxWaiting
}

func sessionSocketPath(id string) (string, error) {
	if !sessionIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("devsy-sessions-%d", os.Geteuid()))
	if err := os.MkdirAll(dir, sessionDirMode); err != nil {
		return "", fmt.Errorf("create session directory: %w", err)
	}
	if err := verifyPrivateDir(dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, id+sessionSocketSuffix), nil
}

func (cmd *sshServerCmd) relaySession() error {
	if !cmd.stdio {
		return errors.New("--session requires --stdio")
	}
	path, err := sessionSocketPath(cmd.session)
	if err != nil {
		return err
	}
	conn, err := cmd.openSession(path)
	if err != nil {
		log.Debugf("session %s is not available: %v", cmd.session, err)
		_, werr := fmt.Fprintln(os.Stdout, resume.BannerGone)
		return werr
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintln(os.Stdout, resume.BannerReady); err != nil {
		return err
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(os.Stdout, conn)
		done <- struct{}{}
	}()
	<-done
	return nil
}

func (cmd *sshServerCmd) openSession(path string) (net.Conn, error) {
	if !cmd.sessionNew {
		return dialSession(path)
	}
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("session %s already exists", cmd.session)
	}
	if err := spawnSessionHost(); err != nil {
		return nil, fmt.Errorf("start session host: %w", err)
	}
	deadline := time.Now().Add(sessionStartTimeout)
	for {
		conn, err := dialSession(path)
		if err == nil {
			return conn, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("session host did not start: %w", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func dialSession(path string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sessionStartTimeout)
	defer cancel()
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}

func sessionHostArgs(args []string) []string {
	out := make([]string, 0, len(args)+1)
	for _, arg := range args {
		if arg != "--"+sessionNewFlag {
			out = append(out, arg)
		}
	}
	return append(out, "--"+sessionHostFlag)
}

func (cmd *sshServerCmd) hostSession(ctx context.Context, server sshserver.Server) error {
	path, err := sessionSocketPath(cmd.session)
	if err != nil {
		return err
	}
	sweepSessions(filepath.Dir(path), sessionMaxWaiting())
	files, err := claimSession(path)
	if err != nil {
		return fmt.Errorf("claim session: %w", err)
	}
	defer files.release()
	ctx, stopSignals := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignals()

	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return fmt.Errorf("listen for session: %w", err)
	}
	defer func() {
		_ = listener.Close()
		_ = os.Remove(path)
	}()

	stream := resume.NewStream(resume.Options{SilenceLimit: sessionSilenceLimit})
	go acceptSessionTransports(listener, stream)
	var abandoned atomic.Bool
	activity := &sessionActivity{
		enabled: cmd.trackActivity,
		start:   agentd.StartActivityWriter,
		lost: func(err error) {
			abandoned.Store(true)
			stream.Fail(err)
		},
	}
	if err := activity.follow(ctx, 0); err != nil {
		return err
	}
	defer activity.close()
	cmd.activity = activity
	go cmd.endAbandonedSession(ctx, stream, files, &abandoned)

	_ = server.Serve(newSingleConnListener(resume.NewConn(stream, "session:"+cmd.session)))
	_ = stream.Close()
	waitSessionClose(stream)
	if abandoned.Load() || ctx.Err() != nil {
		hangUpSessionProcesses()
	}
	return nil
}

func acceptSessionTransports(listener net.Listener, stream *resume.Stream) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			if err := stream.Attach(conn); err != nil {
				log.Debugf("session transport ended: %v", err)
			}
		}()
	}
}

func (cmd *sshServerCmd) endAbandonedSession(
	ctx context.Context,
	stream *resume.Stream,
	files *sessionFiles,
	abandoned *atomic.Bool,
) {
	ticker := time.NewTicker(sessionGraceInterval)
	defer ticker.Stop()
	evictions := make(chan os.Signal, 1)
	notifyEviction(evictions)
	defer signal.Stop(evictions)
	for {
		select {
		case <-ctx.Done():
			abandoned.Store(true)
			stream.Fail(context.Cause(ctx))
			return
		case <-evictions:
			if stream.FailIfDetached(errSessionGrace, func() { abandoned.Store(true) }) {
				return
			}
			continue
		case <-ticker.C:
		}
		if cmd.expireSession(ctx, stream, files, abandoned) {
			return
		}
	}
}

func (cmd *sshServerCmd) expireSession(
	ctx context.Context,
	stream *resume.Stream,
	files *sessionFiles,
	abandoned *atomic.Bool,
) bool {
	if stream.Finished() {
		return true
	}
	waiting := stream.DetachedFor()
	cmd.noteDetached(ctx, files, waiting)
	return waiting > cmd.sessionGrace &&
		stream.FailIfDetached(errSessionGrace, func() { abandoned.Store(true) })
}

func (cmd *sshServerCmd) noteDetached(
	ctx context.Context,
	files *sessionFiles,
	waiting time.Duration,
) {
	files.noteWaiting(waiting)
	if err := cmd.activity.follow(ctx, waiting); err != nil {
		log.Warnf("%v", err)
	}
}

func waitSessionClose(stream *resume.Stream) {
	deadline := time.Now().Add(sessionCloseFlush)
	for !stream.Finished() && stream.DetachedFor() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}

type singleConnListener struct {
	conn   chan net.Conn
	closed chan struct{}
	once   sync.Once
	addr   net.Addr
}

type closeNotifyConn struct {
	net.Conn

	onClose func()
}

func (c *closeNotifyConn) Close() error {
	err := c.Conn.Close()
	c.onClose()
	return err
}

func newSingleConnListener(conn net.Conn) *singleConnListener {
	l := &singleConnListener{
		conn:   make(chan net.Conn, 1),
		closed: make(chan struct{}),
		addr:   conn.LocalAddr(),
	}
	l.conn <- &closeNotifyConn{Conn: conn, onClose: func() { _ = l.Close() }}
	return l
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conn:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *singleConnListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *singleConnListener) Addr() net.Addr { return l.addr }
