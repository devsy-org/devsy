package limit

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	composeConfig   = `{"dockerComposeFile":"compose.yaml","service":"app","workspaceFolder":"/workspaces"}`
	composeServices = `services:
  app:
    image: mcr.microsoft.com/devcontainers/base:ubuntu
    command: [sleep, infinity]
    volumes: [".:/workspaces"]
    networks:
      common: {}
      front:
        aliases: [app-alias]
  peer:
    image: mcr.microsoft.com/devcontainers/python:3-3.15-trixie
    command: [python3, -m, http.server, "8080", --directory, /tmp]
    ports: ["127.0.0.1::8080"]
    networks:
      common: {}
      back:
        aliases: [peer-alias]
`
	composeExtra = `  extra:
    image: mcr.microsoft.com/devcontainers/base:ubuntu
    command: [sleep, infinity]
    networks: [common]
`
	composeNetworks = `networks:
  common: {}
  front: {}
  back: {}
`
	composeAllowed = "registry.npmjs.org"
	composeBlocked = "github.com"
	composeApp     = "app"
	composePeer    = "peer"
	composeAdded   = "extra"
)

type composeFixture struct {
	framework *framework.Framework
	project   string
	dir       string
}

type composeEndpoint struct {
	Aliases []string
}

type composeAttachments map[string]composeEndpoint

var _ = ginkgo.Describe("Compose workspace limits", ginkgo.Label("limit"), func() {
	ginkgo.It("limits every Compose service and restores its networks and aliases",
		ginkgo.SpecTimeout(framework.TimeoutLong()), func(ctx context.Context) {
			fixture := newComposeFixture(ctx)
			verifyComposeLimit(ctx, fixture)
		})
	ginkgo.It("keeps both services limited when an original network is missing",
		ginkgo.SpecTimeout(framework.TimeoutLong()), func(ctx context.Context) {
			f := newComposeFixture(ctx)
			network := f.applyLimit(ctx)
			missing := f.project + "_back"
			f.docker(ctx, "network", "rm", missing)
			out, stderr, err := f.framework.ExecCommandCapture(ctx,
				[]string{"workspace", "limit", f.project, "--off"})
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(out + stderr).To(gomega.ContainSubstring("Compose service peer"))
			gomega.Expect(out + stderr).To(gomega.ContainSubstring("_back"))
			gomega.Expect(f.expectLimited(ctx, composeApp)).To(gomega.Equal(network))
			gomega.Expect(f.expectLimited(ctx, composePeer)).To(gomega.Equal(network))
			f.probeEgress(ctx, composeApp)
			f.probeEgress(ctx, composePeer)
		})
})

func newComposeFixture(ctx context.Context) composeFixture {
	t := ginkgo.GinkgoT()
	t.Setenv("DEVSY_HOME", t.TempDir())
	cwd, err := os.Getwd()
	framework.ExpectNoError(err)
	f := composeFixture{
		framework: framework.NewDefaultFramework(filepath.Join(cwd, "bin")),
		project:   "dvtest-limit-" + strings.ToLower(random.String(8)),
		dir:       t.TempDir(),
	}
	framework.ExpectNoError(f.framework.DevsyProviderAddDocker(ctx, "docker"))
	framework.ExpectNoError(f.framework.DevsyProviderUse(ctx, "docker"))
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(f.dir, ".devcontainer.json"), []byte(composeConfig), 0o600),
	)
	f.writeCompose("")
	ginkgo.DeferCleanup(func(ctx context.Context) {
		framework.ExpectNoError(f.framework.DevsyWorkspaceDelete(ctx, f.project, "--force"))
	}, ginkgo.NodeTimeout(time.Minute))
	f.devsy(ctx, "workspace", "up", f.dir, "--id", f.project, "--ide", "none")
	return f
}

func verifyComposeLimit(ctx context.Context, f composeFixture) {
	originalApp, originalPeer := f.networks(ctx, composeApp), f.networks(ctx, composePeer)
	gomega.Expect(originalApp).To(gomega.HaveLen(2))
	gomega.Expect(originalPeer).To(gomega.HaveLen(2))
	network := f.applyLimit(ctx)
	f.restartAndRecreate(ctx, network)
	f.liftLimit(ctx, originalApp, originalPeer)
}

func (f composeFixture) applyLimit(ctx context.Context) string {
	ginkgo.By("limiting both services and checking allowed and refused hosts")
	msg := f.devsy(ctx, "workspace", "limit", f.project, "--allow-host", composeAllowed)
	gomega.Expect(msg).To(gomega.ContainSubstring("published ports do not work"))
	appNetwork := f.expectLimited(ctx, composeApp)
	gomega.Expect(f.expectLimited(ctx, composePeer)).To(gomega.Equal(appNetwork))
	f.probeEgress(ctx, composeApp)
	f.probeEgress(ctx, composePeer)
	f.probePeers(ctx)
	return appNetwork
}

func (f composeFixture) restartAndRecreate(ctx context.Context, network string) {
	ginkgo.By("stopping and starting the project with the limit on")
	f.devsy(ctx, "workspace", "stop", f.project)
	f.devsy(ctx, "workspace", "up", f.project, "--ide", "none")
	gomega.Expect(f.expectLimited(ctx, composeApp)).To(gomega.Equal(network))
	gomega.Expect(f.expectLimited(ctx, composePeer)).To(gomega.Equal(network))
	f.probePeers(ctx)

	ginkgo.By("starting an additional service without recreating the workspace")
	f.writeCompose(composeExtra)
	app := f.service(ctx, composeApp)
	f.devsy(ctx, "workspace", "up", f.project, "--ide", "none")
	gomega.Expect(f.service(ctx, composeApp)).To(gomega.Equal(app))
	gomega.Expect(f.expectLimited(ctx, composeAdded)).To(gomega.Equal(network))

	ginkgo.By("recreating the project with the limit on")
	f.devsy(ctx, "workspace", "up", f.project, "--recreate", "--ide", "none")
	gomega.Expect(f.service(ctx, composeApp)).NotTo(gomega.Equal(app))
	for _, service := range []string{composeApp, composePeer, composeAdded} {
		gomega.Expect(f.expectLimited(ctx, service)).To(gomega.Equal(network))
	}
	f.probeEgress(ctx, composeAdded)
	f.probePeers(ctx)
}

func (f composeFixture) liftLimit(
	ctx context.Context,
	originalApp, originalPeer composeAttachments,
) {
	ginkgo.By("restoring the original endpoints, including a stopped service")
	peer := f.service(ctx, composePeer)
	f.docker(ctx, "stop", "--time", "1", peer)
	f.devsy(ctx, "workspace", "limit", f.project, "--off")
	gomega.Expect(f.networks(ctx, composeApp)).To(gomega.Equal(originalApp))
	gomega.Expect(f.networks(ctx, composePeer)).To(gomega.Equal(originalPeer))
	addedNetworks := f.networks(ctx, composeAdded)
	gomega.Expect(addedNetworks).To(gomega.HaveLen(1))
	gomega.Expect(addedNetworks).To(gomega.HaveKey(f.project + "_common"))
	gomega.Expect(f.docker(ctx, "inspect", "--format", "{{.State.Running}}", peer)).
		To(gomega.Equal("false"))
	f.docker(ctx, "exec", f.service(ctx, composeApp), "curl", "--noproxy", "*",
		"-fsS", "-m", "10", "https://"+composeAllowed+"/-/ping")
	ginkgo.GinkgoWriter.Println("original networks and aliases restored; direct HTTPS works again")
}

func (f composeFixture) writeCompose(extra string) {
	contents := "name: " + f.project + "\n" + composeServices + extra + composeNetworks
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(f.dir, "compose.yaml"), []byte(contents), 0o600),
	)
}

func (f composeFixture) devsy(ctx context.Context, args ...string) string {
	stdout, stderr, err := f.framework.ExecCommandCapture(ctx, args)
	framework.ExpectNoError(err, "devsy %v: %s %s", args, stdout, stderr)
	return stdout + stderr
}

func (f composeFixture) docker(ctx context.Context, args ...string) string {
	stdout, err := (netlimit.CLI{}).Run(ctx, nil, args...)
	framework.ExpectNoError(err, "docker %v: %s", args, stdout)
	return strings.TrimSpace(string(stdout))
}

func (f composeFixture) service(ctx context.Context, name string) string {
	ids := f.docker(ctx, "ps", "-aq", "--filter", "label=com.docker.compose.project="+f.project,
		"--filter", "label=com.docker.compose.service="+name)
	gomega.Expect(strings.Fields(ids)).To(gomega.HaveLen(1), name)
	return ids
}

func (f composeFixture) networks(ctx context.Context, name string) composeAttachments {
	raw := f.docker(
		ctx,
		"inspect",
		"--format",
		"{{json .NetworkSettings.Networks}}",
		f.service(ctx, name),
	)
	var networks composeAttachments
	framework.ExpectNoError(json.Unmarshal([]byte(raw), &networks), raw)
	return networks
}

func (f composeFixture) expectLimited(ctx context.Context, name string) string {
	attached := f.networks(ctx, name)
	gomega.Expect(attached).To(gomega.HaveLen(1), name)
	for network := range attached {
		gomega.Expect(network).To(gomega.HavePrefix("devsy-limit-"))
		return network
	}
	return ""
}

func (f composeFixture) probeEgress(ctx context.Context, name string) {
	id := f.service(ctx, name)
	const probe = `set -eu
curl -fsS -m 10 "https://$1/-/ping" >/dev/null
printf 'allowed %s\n' "$1"
status=$(curl -fsS -m 10 -o /dev/null -w '%{http_connect}' "https://$2" || true)
printf 'CONNECT %s: %s\n' "$2" "$status"
if curl -fsS -m 3 --noproxy '*' "https://$1/-/ping"; then exit 1; fi`
	out := f.docker(ctx, "exec", id, "sh", "-lc", probe, "probe", composeAllowed, composeBlocked)
	gomega.Expect(out).To(gomega.ContainSubstring("allowed "+composeAllowed), name)
	gomega.Expect(out).To(gomega.ContainSubstring("CONNECT "+composeBlocked+": 403"), name)
	ginkgo.GinkgoWriter.Printf("%s: %s\n", name, out)
}

func (f composeFixture) probePeers(ctx context.Context) {
	id := f.service(ctx, composeApp)
	for _, host := range []string{composePeer, "peer-alias"} {
		const probe = `curl -fsS --retry 3 --retry-connrefused -m 5 -o /dev/null -w '%{http_code}' "http://$1:8080/"`
		out := f.docker(ctx, "exec", id, "sh", "-lc", probe, "peer", host)
		gomega.Expect(out).To(gomega.Equal("200"), host)
		ginkgo.GinkgoWriter.Printf("%s to %s: HTTP %s\n", composeApp, host, out)
	}
}
