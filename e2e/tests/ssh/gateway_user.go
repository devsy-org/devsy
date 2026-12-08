package ssh

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const gwSentinel = "/srv/gw-sentinel"

func gwUserBoundarySpecs(h *gwHarness) {
	gwIt(
		"the final server and the shell run as the granted uid and gid",
		h.userGrantedIdentity,
	)
	gwIt(
		"a root-owned 0600 sentinel is unreadable through exec and sftp while a guest-owned file transfers",
		h.userSentinel,
	)
	gwIt(
		"another ssh username or an exec payload cannot retarget a workspace or run on the host",
		h.userPayloads,
	)
	gwIt(
		"a final server whose account identity drifted from the grant is refused before any channel opens",
		h.userIdentityDrift,
	)
}

func (h *gwHarness) userGrantedIdentity(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "identity")
	gomega.Expect([]any{g.User, g.UID, g.GID}).To(gomega.Equal([]any{gwUser, gwUID, gwUID}))

	shell := h.client(key).openShell(ctx, g.ID)

	gomega.Expect(strings.Fields(shell.shellRun("id -u; id -g; id -un; id -gn"))).
		To(gomega.Equal([]string{"1234", "1234", gwUser, gwUser}))
	servers := h.wsA.finalServers(ctx)
	gomega.Expect(servers).NotTo(gomega.BeEmpty(), "the connection owns a final server")
	for _, line := range servers {
		gomega.Expect(strings.Fields(line)[0]).To(gomega.BeElementOf(gwUser, "1234"),
			"the final server must not run as root: %s", line)
	}
}

func (h *gwHarness) userSentinel(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "sentinel")
	client := h.client(key)
	_, err := h.wsA.dockerExec(ctx, "root",
		"umask 077 && echo top-secret > "+gwSentinel+" && chown root:root "+gwSentinel+
			" && chmod 600 "+gwSentinel)
	framework.ExpectNoError(err)
	_, err = h.wsA.dockerExec(ctx, gwUser, "echo guest-data > ~/guest.txt")
	framework.ExpectNoError(err)
	dir := ginkgo.GinkgoT().TempDir()
	stolen := filepath.Join(dir, "stolen")
	probe := filepath.Join(dir, "probe")
	framework.ExpectNoError(os.WriteFile(probe, []byte("probe"), 0o600))

	noSudo := client.run(ctx, g.ID, "command -v sudo")
	execRead := client.run(ctx, g.ID, "cat "+gwSentinel)
	listRoot := client.run(ctx, g.ID, "ls /root")
	sftpRead := client.sftp(ctx, g.ID, "get "+gwSentinel+" "+stolen+"\n")
	sftpWrite := client.sftp(ctx, g.ID, "put "+probe+" /srv/evil\n")

	gomega.Expect(noSudo.err).To(gomega.HaveOccurred(), "the fixture has no sudo for the guest")
	gomega.Expect(execRead.err).To(gomega.HaveOccurred())
	gomega.Expect(execRead.stdout).NotTo(gomega.ContainSubstring("top-secret"))
	gomega.Expect(listRoot.err).To(gomega.HaveOccurred())
	gomega.Expect(sftpRead.err).To(gomega.HaveOccurred())
	gomega.Expect(sftpRead.stderr + sftpRead.stdout).
		To(gomega.ContainSubstring("Permission denied"))
	_, statErr := os.Stat(stolen)
	gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(), "no sentinel bytes reach the client")
	gomega.Expect(sftpWrite.err).To(gomega.HaveOccurred())
	gomega.Expect(sftpWrite.stderr+sftpWrite.stdout).
		To(gomega.ContainSubstring("Permission denied"), "the refusal comes from the container")
	_, err = h.wsA.dockerExec(ctx, "root", "test ! -e /srv/evil")
	framework.ExpectNoError(err, "the guest must not create a file in a root-owned directory")
	h.userGuestTransfers(ctx, client, g.ID, dir)
}

// userGuestTransfers downloads a guest-owned file and uploads one that must
// land as the guest, not as the intermediate server's account.
func (h *gwHarness) userGuestTransfers(ctx context.Context, c *gwClient, grantID, dir string) {
	ginkgo.GinkgoHelper()
	home := "/home/" + gwUser
	down := c.sftp(ctx, grantID, "get "+home+"/guest.txt "+filepath.Join(dir, "guest.txt")+"\n")
	gomega.Expect(down.err).NotTo(gomega.HaveOccurred(), down.stderr)
	//nolint:gosec // the suite's own temp dir
	got, err := os.ReadFile(filepath.Join(dir, "guest.txt"))
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(string(got))).To(gomega.Equal("guest-data"))

	local := filepath.Join(dir, "upload.txt")
	framework.ExpectNoError(os.WriteFile(local, []byte("uploaded"), 0o600))
	up := c.sftp(ctx, grantID, "put "+local+" "+home+"/upload.txt\n")
	gomega.Expect(up.err).NotTo(gomega.HaveOccurred(), up.stderr)
	owner, err := h.wsA.dockerExec(ctx, "root", "stat -c %u:%g "+home+"/upload.txt")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(owner)).To(gomega.Equal("1234:1234"))
}

func (h *gwHarness) userPayloads(ctx context.Context) {
	key, otherKey := newGwKey(), newGwKey()
	gA := h.grant(ctx, h.wsA, key, "payload-a")
	gB := h.grant(ctx, h.wsB, otherKey, "payload-b")
	client := h.client(key)

	wrongNames := map[string]gwResult{}
	for _, name := range []string{gB.ID, gwUser, gwOtherUser, "root", gwUnknownGrant} {
		wrongNames[name] = client.run(ctx, name, "cat ~/marker")
	}
	for name, res := range wrongNames {
		gomega.Expect(res.err).To(gomega.HaveOccurred(), name)
		gomega.Expect(res.stdout).To(gomega.BeEmpty(), name)
	}

	hostMarker := filepath.Join("/tmp", "gw-host-marker-"+gwRandom(6))
	payload := client.run(ctx, gA.ID,
		"echo $(id -u):$(hostname):`id -un`; cat ~/marker; touch "+hostMarker+"; id")
	h.requirePayloadStayedInContainer(ctx, payload, hostMarker)

	env := client.run(ctx, gA.ID, "printenv GW_INJECT; echo rc=$?", "-o", "SetEnv=GW_INJECT=1")
	gomega.Expect(strings.TrimSpace(env.stdout)).To(gomega.Equal("rc=1"),
		"a client-chosen environment variable is not forwarded")
}

func (h *gwHarness) requirePayloadStayedInContainer(
	ctx context.Context,
	payload gwResult,
	hostMarker string,
) {
	ginkgo.GinkgoHelper()
	hostName, err := os.Hostname()
	framework.ExpectNoError(err)
	containerName, err := h.wsA.dockerExec(ctx, "root", "hostname")
	framework.ExpectNoError(err)
	containerName = strings.TrimSpace(containerName)

	gomega.Expect(payload.stdout).To(gomega.ContainSubstring("1234:"+containerName+":"+gwUser),
		"the payload runs inside the container as the grant's user: %s", payload.stderr)
	gomega.Expect(payload.stdout).To(gomega.ContainSubstring(h.wsA.marker))
	gomega.Expect(payload.stdout).NotTo(gomega.ContainSubstring(h.wsB.marker))
	gomega.Expect(containerName).NotTo(gomega.Equal(hostName))
	_, hostErr := os.Stat(hostMarker)
	gomega.Expect(os.IsNotExist(hostErr)).To(gomega.BeTrue(), "the payload must not touch the host")
	_, err = h.wsA.dockerExec(ctx, "root", "test -e "+hostMarker)
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "the marker was written in the container")
}

// userIdentityDrift covers the final server's startup guard with a real
// container. The runtime that always runs as one fixed non-root user is a
// Kubernetes pod setting, and the docker agent always runs as root and drops to
// the grant's user, so the same guard is exercised through account drift: the
// account's uid changes after the grant was verified.
func (h *gwHarness) userIdentityDrift(ctx context.Context) {
	ws := h.newWorkspace(ctx, "gw-identity-drift")
	key := newGwKey()
	g := h.grant(ctx, ws, key, "drift")
	ok := h.client(key).run(ctx, g.ID, "id -u")
	gomega.Expect(ok.err).NotTo(gomega.HaveOccurred(), ok.stderr)
	gomega.Expect(strings.TrimSpace(ok.stdout)).To(gomega.Equal("1234"))

	_, err := ws.dockerExec(ctx, "root",
		"sed -i 's/^"+gwUser+":x:1234:/"+gwUser+":x:1240:/' /etc/passwd")
	framework.ExpectNoError(err)
	res := h.client(key).run(ctx, g.ID, "echo reached-a-channel")

	gomega.Expect(res.err).To(gomega.HaveOccurred())
	gomega.Expect(res.stdout).To(gomega.BeEmpty(), "no channel may open")
	gomega.Eventually(func() []string { return ws.finalServers(ctx) }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.BeEmpty(),
		"no final server keeps serving under the changed identity")
	gomega.Expect(h.sessionsOf(ctx, g.ID)).To(gomega.BeEmpty())
	gomega.Eventually(h.workerLog).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
		Should(gomega.ContainSubstring("the workspace account does not match the grant"),
			"the final server's startup guard is what refused the connection")
}
