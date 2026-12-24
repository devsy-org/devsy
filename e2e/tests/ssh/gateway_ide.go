package ssh

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	gwBigFileBytes = 3 << 20
	gwMuxSessions  = 4
)

func gwIDESpecs(h *gwHarness) {
	gwIt(
		"one multiplexed connection carries several sessions, a loopback forward, a shell and an sftp transfer at once",
		h.ideMultiplexed,
	)
	gwIt(
		"separate connections for ssh -N -L, a shell and an sftp transfer work at the same time",
		h.ideSeparateConnections,
	)
	gwIt(
		"agent forwarding, remote and unix socket forwards, X11 and non-loopback targets are refused",
		h.ideExclusions,
	)
}

// muxMaster starts an OpenSSH ControlMaster, the way VS Code style clients
// reuse one connection, and returns the option that points sessions at it.
func (c *gwClient) muxMaster(
	ctx context.Context,
	user string,
	extra ...string,
) (string, *gwProc) {
	ginkgo.GinkgoHelper()
	dir, err := os.MkdirTemp("/tmp", "gwcm")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
	control := "ControlPath=" + filepath.Join(dir, "cm")
	master := c.spawn(ctx, user, append([]string{"-M", "-N", "-o", control}, extra...))
	gomega.Eventually(func() error {
		check := c.sshCmd(ctx, user, []string{"-O", "check", "-o", control})

		return runCmd(check, "").err
	}).WithTimeout(gwLongWait).WithPolling(gwPollEvery).Should(gomega.Succeed())

	return control, master
}

func (h *gwHarness) ideMultiplexed(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "ide-mux")
	h.wsA.serveForward(ctx)
	client := h.client(key)
	local := gwFreePort()
	control, _ := client.muxMaster(ctx, g.ID, "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("%s:127.0.0.1:%d", local, gwForwardPort))
	mux := []string{"-o", control}
	shell := client.spawn(ctx, g.ID, mux)
	gomega.Expect(shell.shellRun("echo mux-shell")).To(gomega.Equal("mux-shell"))
	big := filepath.Join(ginkgo.GinkgoT().TempDir(), "big.bin")
	digest := writeRandomFile(big, gwBigFileBytes)

	job := gwMuxJob{client: client, grantID: g.ID, local: local, upload: big, mux: mux}
	sessions, replies, put := job.run(ctx)

	for i := range gwMuxSessions {
		gomega.Expect(sessions[i].err).NotTo(gomega.HaveOccurred(), sessions[i].stderr)
		gomega.Expect(strings.TrimSpace(sessions[i].stdout)).
			To(gomega.Equal(fmt.Sprintf("session-%d:1234", i)))
		gomega.Expect(replies[i].err).NotTo(gomega.HaveOccurred(), "forward read %d", i)
		gomega.Expect(replies[i].stdout).To(gomega.Equal(gwForwardReply))
	}
	gomega.Expect(put.err).NotTo(gomega.HaveOccurred(), put.stderr)
	sum, err := h.wsA.dockerExec(ctx, gwUser, "sha256sum /home/"+gwUser+"/big.bin")
	framework.ExpectNoError(err)
	gomega.Expect(strings.Fields(sum)[0]).To(gomega.Equal(digest))
	gomega.Expect(shell.shellRun("echo mux-shell-still-open")).
		To(gomega.Equal("mux-shell-still-open"))
	gomega.Expect(h.sessionsOf(ctx, g.ID)).To(gomega.HaveLen(1),
		"every session and the forward share the master's one gateway connection")
}

// gwMuxJob is the traffic one multiplexed connection carries at once.
type gwMuxJob struct {
	client  *gwClient
	grantID string
	local   string
	upload  string
	mux     []string
}

// run starts exec sessions, forward reads and an sftp upload together while the
// connection's shell stays open.
func (j gwMuxJob) run(ctx context.Context) (sessions, replies []gwResult, upload gwResult) {
	var wg sync.WaitGroup
	sessions = make([]gwResult, gwMuxSessions)
	replies = make([]gwResult, gwMuxSessions)
	for i := range gwMuxSessions {
		wg.Go(func() {
			cmd := fmt.Sprintf("echo session-%d:$(id -u)", i)
			sessions[i] = j.client.run(ctx, j.grantID, cmd, j.mux...)
		})
		wg.Go(func() {
			text, err := readForward(j.local)
			replies[i] = gwResult{stdout: text, err: err}
		})
	}
	var put gwResult
	wg.Go(func() {
		script := "put " + j.upload + " /home/" + gwUser + "/big.bin\n"
		put = j.client.sftp(ctx, j.grantID, script, j.mux...)
	})
	wg.Wait()

	return sessions, replies, put
}

func (h *gwHarness) ideSeparateConnections(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "ide-split")
	h.wsA.serveForward(ctx)
	client := h.client(key)
	_, local := client.forward(ctx, g.ID, gwForwardPort)
	shell := client.openShell(ctx, g.ID)
	file := filepath.Join(ginkgo.GinkgoT().TempDir(), "split.bin")
	digest := writeRandomFile(file, 1<<20)

	put := client.sftp(ctx, g.ID, "put "+file+" /home/"+gwUser+"/split.bin\n")
	reply, err := readForward(local)

	gomega.Expect(put.err).NotTo(gomega.HaveOccurred(), put.stderr)
	framework.ExpectNoError(err)
	gomega.Expect(reply).To(gomega.Equal(gwForwardReply))
	gomega.Expect(shell.shellRun("sha256sum ~/split.bin")).To(gomega.HavePrefix(digest))
	h.expectSessions(ctx, g.ID, 2) // forward and shell; the sftp connection has ended
}

func (h *gwHarness) ideExclusions(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "ide-excluded")
	client := h.client(key)
	sock, _, cleanupAgent := framework.StartMockSSHAgent(ginkgo.GinkgoT())
	ginkgo.DeferCleanup(cleanupAgent)

	remoteTCP := client.runNoCommand(ctx, g.ID,
		"-N", "-o", "ExitOnForwardFailure=yes", "-R", "127.0.0.1:19999:127.0.0.1:22")
	remoteUnix := client.runNoCommand(ctx, g.ID,
		"-N", "-o", "ExitOnForwardFailure=yes", "-R", "/tmp/gw-remote.sock:127.0.0.1:22")
	agent := client.withEnv("SSH_AUTH_SOCK="+sock).run(ctx, g.ID, "echo S=$SSH_AUTH_SOCK", "-A")
	x11 := client.withEnv("DISPLAY=localhost:99.0").run(ctx, g.ID, "echo D=$DISPLAY",
		"-vv", "-o", "ForwardX11=yes", "-o", "ForwardX11Trusted=yes")

	gomega.Expect(remoteTCP.err).To(gomega.HaveOccurred())
	gomega.Expect(remoteTCP.stderr).To(gomega.ContainSubstring("remote port forwarding failed"))
	gomega.Expect(remoteUnix.err).To(gomega.HaveOccurred())
	gomega.Expect(remoteUnix.stderr).To(gomega.ContainSubstring("remote port forwarding failed"))
	gomega.Expect(agent.err).NotTo(gomega.HaveOccurred(), agent.stderr)
	gomega.Expect(strings.TrimSpace(agent.stdout)).To(gomega.Equal("S="),
		"no agent socket is offered in the container")
	gomega.Expect(x11.stderr).To(gomega.ContainSubstring("X11 forwarding request failed"))
	gomega.Expect(strings.TrimSpace(x11.stdout)).To(gomega.Equal("D="))
	h.requireForwardTargetsRefused(ctx, client, g.ID)
}

// requireForwardTargetsRefused checks that forwards which would leave the
// container's loopback are refused, and never dial a listener on the host.
func (h *gwHarness) requireForwardTargetsRefused(ctx context.Context, c *gwClient, grantID string) {
	ginkgo.GinkgoHelper()
	hostHits := listenAndCount()
	targets := map[string]string{
		"unix socket":      "/tmp/gw-forward.sock",
		"public name":      "example.invalid:80",
		"private address":  "10.255.255.1:22",
		"host loopback":    fmt.Sprintf("127.0.0.1:%d", hostHits.port),
		"wildcard address": "0.0.0.0:22",
	}
	for name, target := range targets {
		p, local := c.forwardSpec(ctx, grantID, target)
		if conn, err := net.Dial("tcp", local); err == nil {
			_ = conn.Close()
		}
		gomega.Eventually(p.errb.String).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
			Should(gomega.ContainSubstring("open failed"), name)
		p.kill()
	}
	gomega.Expect(hostHits.count()).To(gomega.BeZero(),
		"a forward must never dial a listener on the host")
}

// writeRandomFile writes n random bytes and returns their sha256 as hex.
func writeRandomFile(path string, n int) string {
	ginkgo.GinkgoHelper()
	data := make([]byte, n)
	_, err := rand.Read(data)
	framework.ExpectNoError(err)
	framework.ExpectNoError(os.WriteFile(path, data, 0o600))
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// hostListener is a TCP listener on the host that counts accepted connections.
type hostListener struct {
	port int
	hits atomic.Int64
}

func (l *hostListener) count() int64 { return l.hits.Load() }

func listenAndCount() *hostListener {
	ginkgo.GinkgoHelper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	framework.ExpectNoError(err)
	l := &hostListener{port: ln.Addr().(*net.TCPAddr).Port}
	ginkgo.DeferCleanup(ln.Close)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			l.hits.Add(1)
			_ = conn.Close()
		}
	}()

	return l
}
