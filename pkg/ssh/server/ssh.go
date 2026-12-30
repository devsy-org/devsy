package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/shell"
	"github.com/devsy-org/devsy/internal/ssh"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	gossh "golang.org/x/crypto/ssh"
)

// ctxKey is a private type for ssh.Context keys.
type ctxKey int

const (
	ctxKeyConnAgent ctxKey = iota
)

// connAgentIntent is stored on the ssh.Context for every non-reuseSock
// connection. It carries the connection id plus a lazily-populated
// per-connection agent state. The actual listener + socket directory are
// only allocated on the first session that requests agent forwarding.
type connAgentIntent struct {
	connID string
	mu     sync.Mutex
	state  *connAgentState
	setErr error
	inited bool
}

// connAgentState holds the per-connection agent forwarding listener and
// its socket directory. ForwardAgentConnections is started lazily on the
// first session that requests agent forwarding, since it requires an
// ssh.Session to open the auth-agent channel back to the client.
type connAgentState struct {
	listener  net.Listener
	socketDir string
	socket    string
	once      sync.Once
}

// newConnAgentState constructs the per-connection agent state, allocating
// the unix-socket listener and its containing directory. The socket path
// always mirrors listener.Addr().String() so callers cannot drift the two.
func newConnAgentState(connID string) (*connAgentState, error) {
	l, socketDir, err := setupConnectionAgentListener(connID)
	if err != nil {
		return nil, err
	}
	return &connAgentState{
		listener:  l,
		socketDir: socketDir,
		socket:    l.Addr().String(),
	}, nil
}

func (c *connAgentState) sockPath() string {
	return c.socket
}

// startForwarding launches ForwardAgentConnections at most once per
// connection, bound to the first session that requests agent forwarding.
func (c *connAgentState) startForwarding(sess ssh.Session) {
	c.once.Do(func() {
		go ssh.ForwardAgentConnections(c.listener, sess)
	})
}

func (c *connAgentState) close() {
	if c == nil {
		return
	}
	if c.listener != nil {
		_ = c.listener.Close()
	}
	cleanupAgentSocketDir(c.socketDir)
}

const (
	DefaultPort     int = 8022
	DefaultUserPort int = 12023
)

const (
	defaultKeepAliveInterval = 15 * time.Second
	defaultKeepAliveCountMax = 8

	envKeepAliveInterval = "DEVSY_SSH_KEEPALIVE_INTERVAL"
	envKeepAliveCountMax = "DEVSY_SSH_KEEPALIVE_COUNT_MAX"
)

func keepAliveConfig() (time.Duration, int) {
	return keepAliveInterval(), keepAliveCountMax()
}

// KeepAliveConfig returns the keepalive interval and the number of missed
// replies tolerated before a connection is closed. Other SSH servers in this
// repository use it so they share one liveness policy.
func KeepAliveConfig() (time.Duration, int) {
	return keepAliveConfig()
}

func keepAliveInterval() time.Duration {
	v := os.Getenv(envKeepAliveInterval)
	if v == "" {
		return defaultKeepAliveInterval
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	// A larger count would overflow time.Duration and panic time.NewTicker.
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 &&
		int64(secs) <= math.MaxInt64/int64(time.Second) {
		return time.Duration(secs) * time.Second
	}
	log.Errorf(
		"invalid %s=%q, using default %s",
		envKeepAliveInterval, v, defaultKeepAliveInterval,
	)
	return defaultKeepAliveInterval
}

func keepAliveCountMax() int {
	v := os.Getenv(envKeepAliveCountMax)
	if v == "" {
		return defaultKeepAliveCountMax
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	log.Errorf(
		"invalid %s=%q, using default %d",
		envKeepAliveCountMax, v, defaultKeepAliveCountMax,
	)
	return defaultKeepAliveCountMax
}

type Server interface {
	Serve(listener net.Listener) error
	ListenAndServe() error
	// Shutdown gracefully closes the listener and waits for active
	// connections to finish, bounded by ctx. Use Close for an immediate
	// termination.
	Shutdown(ctx context.Context) error
}

type server struct {
	currentUser   string
	shell         []string
	workdir       string
	reuseSock     string
	workspaceExec bool
	sshServer     ssh.Server
}

// ServerOptions configures NewServer.
type ServerOptions struct {
	HostKey          []byte
	Keys             []ssh.PublicKey
	Workdir          string
	ReuseSock        string
	DisableKeepAlive bool
	WorkspaceExec    bool
}

func NewServer(addr string, opts ServerOptions) (Server, error) {
	sh, err := serverShell(opts)
	if err != nil {
		return nil, err
	}

	currentUser, err := user.Current()
	if err != nil {
		return nil, err
	}

	server := &server{
		shell:         sh,
		workdir:       opts.Workdir,
		reuseSock:     opts.ReuseSock,
		currentUser:   currentUser.Username,
		workspaceExec: opts.WorkspaceExec,
		sshServer:     buildSSHServer(addr),
	}

	if opts.DisableKeepAlive {
		server.sshServer.ClientAliveInterval = 0
		server.sshServer.ClientAliveCountMax = 0
	}

	if len(opts.Keys) > 0 {
		server.sshServer.PublicKeyHandler = makePublicKeyHandler(opts.Keys)
	}

	if len(opts.HostKey) > 0 {
		err = server.sshServer.SetOption(ssh.HostKeyPEM(opts.HostKey))
		if err != nil {
			return nil, err
		}
	}

	server.sshServer.Handler = server.handler
	server.sshServer.ConnCallback = server.connCallback
	server.sshServer.ConnectionCompleteCallback = func(conn *gossh.ServerConn, err error) {
		log.Debugf("ssh transport completed remote=%v err=%v", conn.RemoteAddr(), err)
	}
	server.sshServer.ConnectionClosingCallback = cleanupAgentOnConnClosing
	return server, nil
}

func serverShell(opts ServerOptions) ([]string, error) {
	if opts.WorkspaceExec {
		return []string{"/bin/sh"}, nil
	}
	return shell.GetShell("")
}

// buildSSHServer constructs the underlying ssh.Server with its port
// forwarding, channel, request, and SFTP subsystem handlers wired up.
func buildSSHServer(addr string) ssh.Server {
	forwardHandler := &ssh.ForwardedTCPHandler{}
	forwardedUnixHandler := &ssh.ForwardedUnixHandler{}
	keepAliveInterval, keepAliveCountMax := keepAliveConfig()

	return ssh.Server{
		Addr:                addr,
		ClientAliveInterval: keepAliveInterval,
		ClientAliveCountMax: keepAliveCountMax,
		LocalPortForwardingCallback: func(ctx ssh.Context, dhost string, dport uint32) bool {
			log.Debugf("Accepted forward: %s:%d", dhost, dport)
			return true
		},
		ReversePortForwardingCallback: func(ctx ssh.Context, host string, port uint32) bool {
			log.Debugf("attempt to bind %s:%d - %s", host, port, "granted")
			return true
		},
		ReverseUnixForwardingCallback: reverseUnixForwardingCallback,
		ChannelHandlers: map[string]ssh.ChannelHandler{
			"direct-tcpip":                   ssh.DirectTCPIPHandler,
			"direct-streamlocal@openssh.com": ssh.DirectStreamLocalHandler,
			"session":                        ssh.DefaultSessionHandler,
		},
		RequestHandlers: map[string]ssh.RequestHandler{
			"tcpip-forward":                          forwardHandler.HandleSSHRequest,
			"streamlocal-forward@openssh.com":        forwardedUnixHandler.HandleSSHRequest,
			"cancel-streamlocal-forward@openssh.com": forwardedUnixHandler.HandleSSHRequest,
			"cancel-tcpip-forward":                   forwardHandler.HandleSSHRequest,
		},
		SubsystemHandlers: map[string]ssh.SubsystemHandler{
			"sftp": func(s ssh.Session) {
				sftpHandler(s)
			},
		},
	}
}

func reverseUnixForwardingCallback(_ ssh.Context, socketPath string) bool {
	log.Debugf("attempt to bind socket %s", socketPath)

	_, err := os.Stat(socketPath)
	if err == nil {
		log.Debugf("%s already exists, removing", socketPath)

		_ = os.Remove(socketPath)
	}

	return true
}

func makePublicKeyHandler(keys []ssh.PublicKey) func(ctx ssh.Context, key ssh.PublicKey) bool {
	return func(_ ssh.Context, key ssh.PublicKey) bool {
		for _, k := range keys {
			if ssh.KeysEqual(k, key) {
				return true
			}
		}

		log.Debugf("Declined public key")
		return false
	}
}

// cleanupAgentOnConnClosing tears down the per-connection agent state when
// HandleConn observes the inbound channels stream close. Runs synchronously
// in HandleConn's defer chain before sshConn.Wait() - so it fires reliably
// even when the underlying transport is stuck (e.g. in stdio mode where EOF
// on stdin can be delayed by the proxy chain).
func cleanupAgentOnConnClosing(ctx ssh.Context, _ *gossh.ServerConn) {
	v := ctx.Value(ctxKeyConnAgent)
	if v == nil {
		return
	}
	intent, ok := v.(*connAgentIntent)
	if !ok || intent == nil {
		return
	}
	intent.mu.Lock()
	state := intent.state
	intent.mu.Unlock()
	if state == nil {
		log.Debugf("ssh conn close: connID=%s (no listener allocated)", intent.connID)
		return
	}
	sock := state.sockPath()
	state.close()
	log.Debugf("ssh conn close: connID=%s agent_sock=%s cleaned up", intent.connID, sock)
}

// newConnID returns a short hex identifier unique to the connection.
// Uses crypto/rand; on the unlikely event of a rand.Read failure falls
// back to a sha256-of-time derivation so the connection still gets an ID.
// 4 random bytes (8 hex chars) keeps the resulting unix socket path under
// the macOS 104-byte sun_path limit while leaving ~4B values of headroom
// against accidental same-host collisions.
func newConnID(remote string) string {
	var b [4]byte
	_, err := rand.Read(b[:])
	if err == nil {
		return hex.EncodeToString(b[:])
	}
	sum := sha256.Sum256([]byte(remote + strconv.FormatInt(time.Now().UnixNano(), 10)))
	return fmt.Sprintf("%x", sum)[:8]
}

// ensureConnAgentState lazily allocates the per-connection agent listener
// the first time an agent-forwarding session arrives. Subsequent calls
// return the same state (or the same error).
func (intent *connAgentIntent) ensureState() (*connAgentState, error) {
	intent.mu.Lock()
	defer intent.mu.Unlock()
	if intent.inited {
		return intent.state, intent.setErr
	}
	intent.inited = true
	state, err := newConnAgentState(intent.connID)
	intent.state = state
	intent.setErr = err
	return state, err
}

func (s *server) Serve(listener net.Listener) error {
	return s.sshServer.Serve(listener)
}

func (s *server) ListenAndServe() error {
	log.Debugf("Start ssh server on %s", s.sshServer.Addr)
	return s.sshServer.ListenAndServe()
}

func (s *server) Shutdown(ctx context.Context) error {
	return s.sshServer.Shutdown(ctx)
}

func (s *server) handler(sess ssh.Session) {
	var err error
	ptyReq, winCh, isPty := sess.Pty()
	cmd, err := s.getCommand(sess, isPty)
	if err != nil {
		exitWithError(sess, err)
		return
	}

	if ssh.AgentRequested(sess) {
		cleanup, aErr := s.configureAgent(sess, cmd)
		if aErr != nil {
			log.Warnf("continuing without SSH agent forwarding: %v", aErr)
			_, _ = fmt.Fprintf(
				sess.Stderr(),
				"warning: continuing without SSH agent forwarding: %v\n",
				aErr,
			)
		}
		if cleanup != nil {
			defer cleanup()
		}
	}

	// start shell session
	if isPty {
		err = execPTY(ptyExecParams{
			sess:   sess,
			ptyReq: ptyReq,
			winCh:  winCh,
			cmd:    cmd,
		})
	} else {
		err = execNonPTY(sess, cmd)
	}

	// exit session
	exitWithError(sess, err)
}

func (s *server) getCommand(sess ssh.Session, isPty bool) (*exec.Cmd, error) {
	secretEnv, err := readSessionSecretEnvironment(config.SecretsEnvDir)
	if err != nil {
		return nil, fmt.Errorf("prepare session secret environment: %w", err)
	}
	limitEnv, err := readEnvironmentFile(config.LimitEnvFile)
	if err != nil {
		return nil, fmt.Errorf("prepare the workspace limit environment: %w", err)
	}
	return s.getCommandWithSecretEnvironment(sess, isPty, append(secretEnv, limitEnv...))
}

func (s *server) getCommandWithSecretEnvironment(
	sess ssh.Session,
	isPty bool,
	secretEnv []string,
) (*exec.Cmd, error) {
	user := sess.User()
	if user == s.currentUser {
		user = ""
	}

	prepareIdentity := prepareExecIdentity
	if s.workspaceExec {
		prepareIdentity = prepareWorkspaceExecIdentity
		isPty = false
	}

	//nolint:gosec // G204: shell configured by the ssh server, not user input
	cmd := exec.Command(s.shell[0], buildShellArgs(s.shell[1:], sess, isPty)...)
	cmd.Env = mergeSessionEnvironment(os.Environ(), secretEnv, sess.Environ())
	handled, err := prepareIdentity(cmd, user)
	if err != nil {
		return nil, err
	}
	if user != "" && !handled {
		//nolint:gosec // G204: args built from session request in the ssh server
		suCmd := exec.Command("su", buildSuArgs(sess, isPty)...)
		suCmd.Env = cmd.Env
		cmd = suCmd
	}

	if handled {
		cmd.Dir = findWorkdirWithHome(s.workdir, cmd.Dir)
	} else {
		cmd.Dir = findWorkdir(s.workdir, user)
	}
	return cmd, nil
}

// buildSuArgs builds the "su" argv for running sess's command as sess.User().
func buildSuArgs(sess ssh.Session, isPty bool) []string {
	args := []string{}
	if isPty {
		args = append(args, "-")
	}
	args = append(args, sess.User())
	if len(sess.RawCommand()) > 0 {
		args = append(args, "-c", sess.RawCommand())
	}
	return args
}

// buildShellArgs builds the argv for running sess's command via the
// server's configured shell, given its args beyond the executable itself.
func buildShellArgs(shellArgs []string, sess ssh.Session, isPty bool) []string {
	args := append([]string{}, shellArgs...)
	if isPty {
		args = append(args, "-l")
	}
	if len(sess.RawCommand()) > 0 {
		args = append(args, "-c", sess.RawCommand())
	}
	return args
}

func noCleanup() {}

func (s *server) configureAgent(sess ssh.Session, cmd *exec.Cmd) (func(), error) {
	if s.reuseSock != "" {
		// openvscode backhaul / explicit shared-socket mode: keep the
		// existing per-session listener behavior.
		l, tmpDir, err := setupAgentListener(s.reuseSock)
		if err != nil {
			return nil, err
		}

		go ssh.ForwardAgentConnections(l, sess)

		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", "SSH_AUTH_SOCK", l.Addr().String()))
		return func() {
			_ = l.Close()
			_ = os.RemoveAll(tmpDir)
		}, nil
	}

	intent, _ := sess.Context().Value(ctxKeyConnAgent).(*connAgentIntent)
	if intent == nil {
		log.Debugf("agent requested but no connection-scoped agent intent available")
		return noCleanup, nil
	}

	// Common interactive case: lazily allocate the connection-scoped
	// listener on first request, then reuse it for every subsequent
	// session on the same connection. ForwardAgentConnections needs an
	// ssh.Session to open the auth-agent channel, so it is bound to
	// the first session that requests agent forwarding.
	state, err := intent.ensureState()
	if err != nil || state == nil {
		return nil, err
	}
	state.startForwarding(sess)
	cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", "SSH_AUTH_SOCK", state.sockPath()))
	return noCleanup, nil
}

// connCallback is invoked once per inbound SSH connection. Outside the
// explicit reuseSock (openvscode backhaul) mode it stores a lightweight
// intent on the ssh.Context and schedules a teardown goroutine. The agent
// listener itself is allocated lazily on the first session that requests
// agent forwarding, so failed-auth probes never touch the filesystem.
func (s *server) connCallback(ctx ssh.Context, conn net.Conn) net.Conn {
	// Preserve the openvscode backhaul path: when a reuseSock is provided,
	// the per-session setupAgentListener(reuseSock) path is the intended
	// behavior. Skip setting up a per-connection listener here.
	if s.reuseSock != "" {
		return conn
	}

	intent := &connAgentIntent{connID: newConnID(conn.RemoteAddr().String())}
	ctx.SetValue(ctxKeyConnAgent, intent)

	log.Debugf("ssh conn open: connID=%s remote=%s", intent.connID, conn.RemoteAddr())
	return conn
}
