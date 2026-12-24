package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	cryptossh "golang.org/x/crypto/ssh"
)

func gwRandom(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)

	return hex.EncodeToString(buf)
}

// gwKey is a client key generated at test time. Nothing is read from disk.
type gwKey struct {
	path    string
	pubPath string
	signer  cryptossh.Signer
}

func newGwKey() *gwKey {
	ginkgo.GinkgoHelper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	framework.ExpectNoError(err)
	signer, err := cryptossh.NewSignerFromKey(priv)
	framework.ExpectNoError(err)
	block, err := cryptossh.MarshalPrivateKey(priv, "")
	framework.ExpectNoError(err)
	sshPub, err := cryptossh.NewPublicKey(pub)
	framework.ExpectNoError(err)
	dir := ginkgo.GinkgoT().TempDir()
	k := &gwKey{
		path:    filepath.Join(dir, "id"),
		pubPath: filepath.Join(dir, "id.pub"),
		signer:  signer,
	}
	framework.ExpectNoError(os.WriteFile(k.path, pem.EncodeToMemory(block), 0o600))
	framework.ExpectNoError(os.WriteFile(k.pubPath, cryptossh.MarshalAuthorizedKey(sshPub), 0o600))

	return k
}

// gwClient builds real OpenSSH client invocations against the gateway listener
// with the strict host key check the generated client config asks for.
type gwClient struct {
	h          *gwHarness
	key        *gwKey
	knownHosts string
	env        []string
}

func (h *gwHarness) client(key *gwKey) *gwClient {
	return &gwClient{h: h, key: key, knownHosts: h.knownHosts}
}

// withEnv returns a client whose processes see extra environment entries.
func (c *gwClient) withEnv(env ...string) *gwClient {
	n := *c
	n.env = append(append([]string{}, c.env...), env...)

	return &n
}

// withKnownHosts returns a client that trusts a different known-hosts file.
func (c *gwClient) withKnownHosts(path string) *gwClient {
	n := *c

	n.knownHosts = path

	return &n
}

func (c *gwClient) baseArgs() []string {
	host, port, _ := net.SplitHostPort(c.h.addr)

	return []string{
		"-F", os.DevNull,
		"-i", c.key.path,
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "UserKnownHostsFile=" + c.knownHosts,
		"-o", "HostKeyAlias=" + c.h.alias,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "ConnectTimeout=60",
		"-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=6",
		"-o", "Hostname=" + host,
		"-o", "Port=" + port,
	}
}

// sshCmd is `ssh OPTS user@gateway REMOTE...`. REMOTE is one shell string.
func (c *gwClient) sshCmd(
	ctx context.Context,
	user string,
	opts []string,
	remote ...string,
) *exec.Cmd {
	args := append(c.baseArgs(), opts...)
	args = append(args, user+"@gateway")
	args = append(args, remote...)
	cmd := exec.CommandContext(ctx, "ssh", args...) //nolint:gosec // the suite names its own client
	cmd.Env = append(os.Environ(), c.env...)

	return cmd
}

// gwResult is the outcome of a finished client process.
type gwResult struct {
	stdout string
	stderr string
	code   int
	err    error
}

func runCmd(cmd *exec.Cmd, stdin string) gwResult {
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	err := cmd.Run()
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}

	return gwResult{stdout: out.String(), stderr: errb.String(), code: code, err: err}
}

// run executes one command through the gateway and waits for it.
func (c *gwClient) run(ctx context.Context, user, command string, opts ...string) gwResult {
	ctx, cancel := context.WithTimeout(ctx, gwCmdBudget)
	defer cancel()

	return runCmd(c.sshCmd(ctx, user, opts, command), "")
}

// runNoCommand runs a client that has no remote command, such as `ssh -N -R`,
// and waits for it to end.
func (c *gwClient) runNoCommand(ctx context.Context, user string, opts ...string) gwResult {
	ctx, cancel := context.WithTimeout(ctx, gwCmdBudget)
	defer cancel()

	return runCmd(c.sshCmd(ctx, user, opts), "")
}

// sftp runs a batch of sftp commands through the gateway.
func (c *gwClient) sftp(ctx context.Context, user, script string, opts ...string) gwResult {
	ctx, cancel := context.WithTimeout(ctx, gwCmdBudget)
	defer cancel()
	args := append(c.baseArgs(), opts...)
	args = append(args, "-b", "-", user+"@gateway")
	//nolint:gosec // the suite names its own client
	cmd := exec.CommandContext(ctx, "sftp", args...)
	cmd.Env = append(os.Environ(), c.env...)

	return runCmd(cmd, script)
}

// lockedBuffer is an io.Writer that is safe to read while a process writes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// gwProc is a long-lived client process, such as an open shell or `ssh -N -L`.
type gwProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	out    *lockedBuffer
	errb   *lockedBuffer
	done   chan struct{}
	waitEr error
}

// spawn starts a client that stays open. Its stdin is a pipe, so with no
// remote command it is an interactive shell session without a terminal.
func (c *gwClient) spawn(ctx context.Context, user string, opts []string) *gwProc {
	ginkgo.GinkgoHelper()

	return startProc(c.sshCmd(ctx, user, opts))
}

// startProc starts cmd with a stdin pipe and captured output, and kills it at
// the end of the enclosing spec.
func startProc(cmd *exec.Cmd) *gwProc {
	ginkgo.GinkgoHelper()
	p := &gwProc{cmd: cmd, out: &lockedBuffer{}, errb: &lockedBuffer{}, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = p.out, p.errb
	stdin, err := cmd.StdinPipe()
	framework.ExpectNoError(err)
	p.stdin = stdin
	framework.ExpectNoError(cmd.Start())
	go func() {
		p.waitEr = cmd.Wait()
		close(p.done)
	}()
	ginkgo.DeferCleanup(p.kill)

	return p
}

func (p *gwProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *gwProc) kill() {
	if p.cmd.Process != nil && !p.exited() {
		_ = p.cmd.Process.Kill()
	}
	<-p.done
}

func (p *gwProc) exitCode() int {
	if !p.exited() || p.cmd.ProcessState == nil {
		return -1
	}

	return p.cmd.ProcessState.ExitCode()
}

// send writes a line to the remote shell.
func (p *gwProc) send(line string) {
	ginkgo.GinkgoHelper()
	_, err := io.WriteString(p.stdin, line+"\n")
	framework.ExpectNoError(err)
}

// expect waits until stdout holds substr.
func (p *gwProc) expect(substr string, within time.Duration) {
	ginkgo.GinkgoHelper()
	gomega.Eventually(p.out.String).WithTimeout(within).WithPolling(gwPollEvery).
		Should(gomega.ContainSubstring(substr),
			"stderr so far: %s", p.errb.String())
}

// shellRun sends a command to an open shell and returns what it printed up to
// a unique end marker.
func (p *gwProc) shellRun(command string) string {
	ginkgo.GinkgoHelper()
	end := "END-" + gwRandom(6)
	start := len(p.out.String())
	p.send(command + "; echo " + end)
	p.expect(end, gwShortWait)

	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(p.out.String()[start:]), end))
}

// openShell starts a gateway shell session and proves it is a live shell.
func (c *gwClient) openShell(ctx context.Context, user string) *gwProc {
	ginkgo.GinkgoHelper()
	p := c.spawn(ctx, user, nil)
	gomega.Expect(p.shellRun("echo shell-ready")).To(gomega.Equal("shell-ready"))

	return p
}

// forward starts `ssh -N -L local:127.0.0.1:remotePort` and returns the local
// address once OpenSSH has bound it.
func (c *gwClient) forward(
	ctx context.Context,
	user string,
	remotePort int,
	extra ...string,
) (proc *gwProc, local string) {
	ginkgo.GinkgoHelper()
	local = gwFreePort()
	opts := append([]string{
		"-N", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("%s:127.0.0.1:%d", local, remotePort),
	}, extra...)
	p := c.spawn(ctx, user, opts)
	gomega.Eventually(func() error {
		if p.exited() {
			return fmt.Errorf("forward client exited early: %s", p.errb.String())
		}
		conn, err := net.DialTimeout("tcp", local, time.Second)
		if err == nil {
			_ = conn.Close()
		}

		return err
	}).WithTimeout(gwLongWait).WithPolling(gwPollEvery).Should(gomega.Succeed())

	return p, local
}

// forwardSpec starts `ssh -N -L spec` and returns the local address once
// OpenSSH has bound it. Unlike forward it does not exit when the far side
// cannot be reached, so a spec can watch the refusal.
func (c *gwClient) forwardSpec(
	ctx context.Context,
	user, remote string,
) (proc *gwProc, local string) {
	ginkgo.GinkgoHelper()
	local = gwFreePort()
	p := c.spawn(ctx, user, []string{"-N", "-L", local + ":" + remote})
	gomega.Eventually(func() error {
		if p.exited() {
			return fmt.Errorf("forward client exited early: %s", p.errb.String())
		}
		conn, err := net.DialTimeout("tcp", local, time.Second)
		if err == nil {
			_ = conn.Close()
		}

		return err
	}).WithTimeout(gwLongWait).WithPolling(gwPollEvery).Should(gomega.Succeed())

	return p, local
}

// readForward connects to a local forward and returns what the far side sent.
func readForward(addr string) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	data, err := io.ReadAll(conn)

	return strings.TrimSpace(string(data)), err
}

// gwUnsignedSigner offers a public key and refuses to prove possession, which
// is what a key query without a signature looks like to the server.
type gwUnsignedSigner struct{ pub cryptossh.PublicKey }

func (s gwUnsignedSigner) PublicKey() cryptossh.PublicKey { return s.pub }

func (gwUnsignedSigner) Sign(io.Reader, []byte) (*cryptossh.Signature, error) {
	return nil, errors.New("probe client will not sign")
}

// probeKeyQuery runs the public-key query step of the handshake for user and
// then refuses to sign. It reports whether the dial failed, as it must.
func (h *gwHarness) probeKeyQuery(user string, key *gwKey) error {
	_, err := cryptossh.Dial("tcp", h.addr, &cryptossh.ClientConfig{
		User: user,
		Auth: []cryptossh.AuthMethod{
			cryptossh.PublicKeys(gwUnsignedSigner{key.signer.PublicKey()}),
		},
		HostKeyCallback: cryptossh.InsecureIgnoreHostKey(), //nolint:gosec // loopback probe
		Timeout:         10 * time.Second,
	})

	return err
}

// probeTCP opens and closes a TCP connection without any SSH bytes.
func (h *gwHarness) probeTCP() {
	ginkgo.GinkgoHelper()
	conn, err := net.DialTimeout("tcp", h.addr, 5*time.Second)
	framework.ExpectNoError(err)
	framework.ExpectNoError(conn.Close())
}
