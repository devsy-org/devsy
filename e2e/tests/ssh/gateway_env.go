package ssh

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	gatewaycmd "github.com/devsy-org/devsy/cmd/gateway"
	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Label for every spec that drives the shared SSH gateway.
const gwLabel = "ssh-gateway"

const gwContextFlag = "--context"

const (
	gwFixture     = "tests/ssh/testdata/gateway"
	gwUser        = "devguest"
	gwUID         = 1234
	gwOtherUser   = "devother"
	gwPollEvery   = 250 * time.Millisecond
	gwShortWait   = 30 * time.Second
	gwLongWait    = 2 * time.Minute
	gwSetupBudget = 15 * time.Minute
	gwCmdBudget   = 90 * time.Second
	// gwForwardPort is served by a throwaway listener inside the container.
	gwForwardPort = 8123
)

// gwWorkspace is one real docker workspace built from the gateway fixture.
type gwWorkspace struct {
	id     string
	uid    string
	dir    string
	marker string
}

// gwHarness is the state shared by every gateway spec: one private Devsy home,
// one worker on one host port, and the docker workspaces built once.
type gwHarness struct {
	f           *framework.Framework
	home        string
	addr        string
	alias       string
	fingerprint string
	knownHosts  string
	wsA, wsB    *gwWorkspace
	wsL         *gwWorkspace
}

// gw runs `devsy gateway ARGS --result-format json` and returns stdout.
func (h *gwHarness) gw(ctx context.Context, args ...string) (string, error) {
	full := append([]string{"gateway"}, args...)
	full = append(full, "--result-format", "json")
	out, stderr, err := h.f.ExecCommandCapture(ctx, full)
	if err != nil {
		return out, fmt.Errorf("devsy gateway %s: %w: %s", strings.Join(args, " "), err, stderr)
	}

	return out, nil
}

func (h *gwHarness) gwInto(ctx context.Context, into any, args ...string) {
	ginkgo.GinkgoHelper()
	out, err := h.gw(ctx, args...)
	framework.ExpectNoError(err)
	framework.ExpectNoError(json.Unmarshal([]byte(out), into), "decode %q", out)
}

func (h *gwHarness) status(ctx context.Context) gatewaycmd.StatusView {
	ginkgo.GinkgoHelper()
	var v gatewaycmd.StatusView
	h.gwInto(ctx, &v, "status")

	return v
}

// sessions lists the live connections of one grant. A failed query is an
// error, never an empty list.
func (h *gwHarness) sessions(ctx context.Context, grantID string) ([]gateway.ConnInfo, error) {
	out, err := h.gw(ctx, "sessions")
	if err != nil {
		return nil, err
	}
	var all []gateway.ConnInfo
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return nil, fmt.Errorf("decode %q: %w", out, err)
	}
	var mine []gateway.ConnInfo
	for _, c := range all {
		if c.GrantID == grantID {
			mine = append(mine, c)
		}
	}

	return mine, nil
}

// sessionsOf is sessions that fails the spec when the query fails.
func (h *gwHarness) sessionsOf(ctx context.Context, grantID string) []gateway.ConnInfo {
	ginkgo.GinkgoHelper()
	conns, err := h.sessions(ctx, grantID)
	framework.ExpectNoError(err)

	return conns
}

// expectSessions waits for the grant's connection count. The worker closes the
// client transport before it drops the registry entry, so a read right after a
// client exits or a revoke can still see the old connection.
func (h *gwHarness) expectSessions(ctx context.Context, grantID string, want int) {
	ginkgo.GinkgoHelper()
	gomega.Eventually(func() (int, error) {
		conns, err := h.sessions(ctx, grantID)

		return len(conns), err
	}).WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Equal(want),
		"connections of grant %s", grantID)
}

func (h *gwHarness) grantState(ctx context.Context, grantID string) string {
	ginkgo.GinkgoHelper()
	var v gatewaycmd.ListView
	h.gwInto(ctx, &v, "list")
	for _, g := range v.Grants {
		if g.ID == grantID {
			return g.State
		}
	}

	return "missing"
}

// grantWorkspaceID is the workspace name the policy last saw for a grant.
func (h *gwHarness) grantWorkspaceID(ctx context.Context, grantID string) string {
	ginkgo.GinkgoHelper()
	var v gatewaycmd.ListView
	h.gwInto(ctx, &v, "list")
	for _, g := range v.Grants {
		if g.ID == grantID {
			return g.WorkspaceID
		}
	}

	return ""
}

// uidIn returns the UID of a workspace record in another context.
func (h *gwHarness) uidIn(ctx context.Context, id, contextName string) string {
	ginkgo.GinkgoHelper()
	out, _, err := h.f.ExecCommandCapture(ctx,
		[]string{"workspace", "list", gwContextFlag, contextName, "--result-format", "json"})
	framework.ExpectNoError(err)
	var records []struct{ ID, UID string }
	framework.ExpectNoError(json.Unmarshal([]byte(out), &records))
	for _, r := range records {
		if r.ID == id {
			return r.UID
		}
	}
	ginkgo.Fail("workspace " + id + " not found in context " + contextName)

	return ""
}

// enable turns remote access on for a workspace.
func (h *gwHarness) enable(ctx context.Context, id string, extra ...string) {
	ginkgo.GinkgoHelper()
	_, err := h.gw(ctx, append([]string{"enable", id}, extra...)...)
	framework.ExpectNoError(err)
}

// grant authorizes key for ws as the fixture user and enables the workspace.
func (h *gwHarness) grant(
	ctx context.Context,
	ws *gwWorkspace,
	key *gwKey,
	label string,
) gatewaycmd.GrantView {
	ginkgo.GinkgoHelper()

	return h.grantWith(ctx, key, gwGrant{workspace: ws.id, label: label})
}

// gwGrant names a grant request. An empty context is the default context.
type gwGrant struct {
	workspace string
	label     string
	context   string
}

func (h *gwHarness) grantWith(ctx context.Context, key *gwKey, g gwGrant) gatewaycmd.GrantView {
	ginkgo.GinkgoHelper()
	var scope []string
	if g.context != "" {
		scope = []string{gwContextFlag, g.context}
	}
	args := append([]string{
		"grant", g.workspace, "--name", g.label, "--public-key-file", key.pubPath, "--user", gwUser,
	}, scope...)
	var v gatewaycmd.GrantView
	h.gwInto(ctx, &v, args...)
	h.enable(ctx, g.workspace, scope...)

	return v
}

func (h *gwHarness) revoke(ctx context.Context, grantID string) gatewaycmd.RevokeResult {
	ginkgo.GinkgoHelper()
	var v gatewaycmd.RevokeResult
	h.gwInto(ctx, &v, "revoke", grantID)

	return v
}

// newWorkspace builds one fixture workspace under id and removes it at the end
// of the enclosing container.
func (h *gwHarness) newWorkspace(ctx context.Context, id string) *gwWorkspace {
	ginkgo.GinkgoHelper()
	dir := framework.CopyTestdataNoChdir(gwFixture)
	framework.ExpectNoError(h.f.DevsyUp(ctx, dir, "--id", id))
	rec, err := h.f.FindWorkspace(ctx, id)
	framework.ExpectNoError(err)
	ws := &gwWorkspace{id: id, uid: rec.UID, dir: dir, marker: "marker-" + id + "-" + gwRandom(6)}
	// Registered before the marker write, which can fail.
	ginkgo.DeferCleanup(func(c context.Context) { h.removeWorkspace(c, ws) })
	h.ownerSh(ctx, ws, "echo "+ws.marker+" > ~/marker")

	return ws
}

// removeWorkspace deletes the workspace through devsy. It then removes what is
// left under the record's UID, in case the delete found no record, so a failed
// spec never leaves a container or an agent volume behind.
func (h *gwHarness) removeWorkspace(parent context.Context, ws *gwWorkspace) {
	ctx, cancel := framework.DetachedCleanupContext(parent, 2*time.Minute)
	defer cancel()
	_ = h.f.CleanupWorkspace(ctx, ws.id)
	gwRemoveContainersOf(ctx, ws)
	_, _ = gwDocker(ctx, "volume", "rm", "devsy-agent-"+ws.uid)
}

// up starts the workspace again through the owner's ordinary `devsy up`. It
// restores a workspace whose container a spec removed. The record keeps its
// UID, so existing grants stay valid.
func (h *gwHarness) up(ctx context.Context, ws *gwWorkspace) {
	ginkgo.GinkgoHelper()
	framework.ExpectNoError(h.f.DevsyUp(ctx, ws.dir, "--id", ws.id))
}

// ownerSh runs a command through the owner's ordinary `devsy ssh`.
func (h *gwHarness) ownerSh(ctx context.Context, ws *gwWorkspace, command string) string {
	ginkgo.GinkgoHelper()
	out, err := h.f.DevsySSH(ctx, ws.id, command)
	framework.ExpectNoError(err)

	return out
}

// containers lists the container IDs the workspace record owns.
func (ws *gwWorkspace) containers(ctx context.Context) []string {
	ginkgo.GinkgoHelper()
	out, err := gwDocker(
		ctx, "ps", "-aq", "--no-trunc", "--filter", "label=dev.containers.id="+ws.uid,
	)
	framework.ExpectNoError(err)

	return strings.Fields(out)
}

func (ws *gwWorkspace) container(ctx context.Context) string {
	ginkgo.GinkgoHelper()
	ids := ws.containers(ctx)
	gomega.Expect(ids).To(gomega.HaveLen(1), "workspace %s must own exactly one container", ws.id)

	return ids[0]
}

func (ws *gwWorkspace) state(ctx context.Context) string {
	ginkgo.GinkgoHelper()
	out, err := gwDocker(ctx, "inspect", "-f", "{{.State.Status}}", ws.container(ctx))
	framework.ExpectNoError(err)

	return strings.TrimSpace(out)
}

// dockerExec runs a shell command in the workspace container as user.
func (ws *gwWorkspace) dockerExec(ctx context.Context, user, command string) (string, error) {
	ginkgo.GinkgoHelper()

	return gwDocker(ctx, "exec", "-u", user, ws.container(ctx), "sh", "-c", command)
}

// gwRemoveContainersOf removes the containers a workspace record owns. It only
// ever names containers found by the UID of a record this suite created.
func gwRemoveContainersOf(ctx context.Context, ws *gwWorkspace) {
	for _, id := range ws.containers(ctx) {
		_, _ = gwDocker(ctx, "rm", "-f", id)
	}
}

// finalServers lists "user args" lines of the per-user SSH servers that track
// activity, one per authenticated gateway connection.
func (ws *gwWorkspace) finalServers(ctx context.Context) []string {
	ginkgo.GinkgoHelper()
	out, err := gwDocker(ctx, "exec", ws.container(ctx), "ps", "-o", "user,args")
	framework.ExpectNoError(err)
	var servers []string
	for line := range strings.SplitSeq(out, "\n") {
		if strings.Contains(line, "ssh-server") && strings.Contains(line, "--track-activity") &&
			!strings.Contains(line, "ps -o") {
			servers = append(servers, strings.TrimSpace(line))
		}
	}

	return servers
}

// activityMTime is the heartbeat file the inactivity timer reads.
func (ws *gwWorkspace) activityMTime(ctx context.Context) int64 {
	ginkgo.GinkgoHelper()
	out, err := ws.dockerExec(ctx, "root", "stat -c %Y /tmp/devsy.activity 2>/dev/null || echo 0")
	framework.ExpectNoError(err)
	var n int64
	_, _ = fmt.Sscan(strings.TrimSpace(out), &n)

	return n
}

// serveForward starts a one-line TCP service on container loopback unless one
// already answers, and returns once it does. It is bound to the container, not
// the host.
func (ws *gwWorkspace) serveForward(ctx context.Context) {
	ginkgo.GinkgoHelper()
	probe := fmt.Sprintf("nc -w 1 127.0.0.1 %d </dev/null", gwForwardPort)
	_, err := ws.dockerExec(ctx, gwUser, fmt.Sprintf(
		"%s >/dev/null 2>&1 || (nohup nc -ll -s 127.0.0.1 -p %d -e /bin/echo %s >/dev/null 2>&1 &)",
		probe, gwForwardPort, gwForwardReply,
	))
	framework.ExpectNoError(err)
	gomega.Eventually(func() error {
		_, err := ws.dockerExec(ctx, gwUser, probe)

		return err
	}).WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Succeed())
}

const gwForwardReply = "forward-reply"

// gwDocker runs the docker CLI. Callers only name containers they resolved
// from a workspace record created by this suite.
func gwDocker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // fixed docker CLI
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, out)
	}

	return strings.TrimSpace(string(out)), nil
}

// workerLog returns what the worker process wrote to its log stream. It holds
// no secrets: the worker never logs keys, commands or terminal data.
func (h *gwHarness) workerLog() string {
	ginkgo.GinkgoHelper()
	store, err := gateway.OpenDefault()
	framework.ExpectNoError(err)
	path, err := config.DefaultPathManager().ProcessStreamsFile(gateway.WorkerProcessName(store))
	framework.ExpectNoError(err)
	data, err := os.ReadFile(path) // #nosec G304 -- the worker log path of this suite's own home
	if err != nil {
		return ""
	}

	return string(data)
}

// gwFreePort returns a loopback host:port that was free a moment ago and that
// the gateway accepts (1024-65535, not 2222).
func gwFreePort() string {
	ginkgo.GinkgoHelper()
	for range 50 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		framework.ExpectNoError(err)
		addr := ln.Addr().String()
		framework.ExpectNoError(ln.Close())
		if _, err := gateway.ParseListenAddress(addr); err == nil {
			return addr
		}
	}
	ginkgo.Fail("no usable free port")

	return ""
}

// gwStopWorker is the cleanup for a started worker. It never fails a spec.
func (h *gwHarness) stopWorker(parent context.Context) {
	ctx, cancel := framework.DetachedCleanupContext(parent, time.Minute)
	defer cancel()
	_, _ = h.gw(ctx, "stop")
}

func gwHome() string {
	ginkgo.GinkgoHelper()
	// Short on purpose: unix socket paths under the home, such as the agent
	// socket, are limited to about 100 bytes on macOS, and its default temp
	// directory is already long.
	home, err := os.MkdirTemp("/tmp", "dgw")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(func() { _ = os.RemoveAll(home) })

	return filepath.Join(home, "h")
}
