package ssh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	gatewaycmd "github.com/devsy-org/devsy/cmd/gateway"
	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
)

const gwSpecBudget = 8 * time.Minute

// gwIt registers one ordered spec with the suite's per-spec budget.
func gwIt(name string, body func(context.Context)) {
	ginkgo.It(name, ginkgo.SpecTimeout(gwSpecBudget), body)
}

// The gateway specs share one private Devsy home, one worker and the docker
// workspaces built in setup. Specs run in order. Each spec that changes shared
// state creates its own grants and puts the state back, and the destructive
// ones build their own workspace.
//
// A real VS Code client is not available in CI. The IDE specs cover the
// transport shapes OpenSSH uses for it instead: several sessions multiplexed
// over one connection (ControlMaster) and `ssh -N -L` loopback forwards.
var _ = ginkgo.Describe(
	"devsy gateway shared SSH access",
	ginkgo.Label(gwLabel),
	ginkgo.Ordered,
	func() {
		h := &gwHarness{}

		ginkgo.BeforeAll(func(ctx ginkgo.SpecContext) { h.setup(ctx) },
			ginkgo.NodeTimeout(gwSetupBudget))

		gwRoutingSpecs(h)
		gwStoppedSpecs(h)
		gwUserBoundarySpecs(h)
		gwIDESpecs(h)
		gwRevocationSpecs(h)
		gwActivitySpecs(h)
		gwIdentitySpecs(h)
		gwListenerSpecs(h)
	},
)

// setup builds everything the specs share: an isolated home, the docker
// provider, three workspaces and a running gateway worker with a known-hosts
// file.
func (h *gwHarness) setup(ctx context.Context) {
	ginkgo.GinkgoHelper()
	framework.SkipOnWindows("the gateway suite drives OpenSSH and docker")
	for _, bin := range []string{"ssh", "sftp", "docker"} {
		_, err := exec.LookPath(bin)
		framework.ExpectNoError(err, "%s must be on PATH", bin)
	}
	initialDir, err := os.Getwd()
	framework.ExpectNoError(err)

	h.home = gwHome()
	// The path manager caches the home it first saw, so reset it around the change.
	ginkgo.DeferCleanup(config.ResetPathManager)
	framework.SetEnvForSpec("DEVSY_HOME", h.home)
	config.ResetPathManager()
	isolateUserHome(h.home)
	h.f, err = framework.SetupDockerProvider(initialDir+"/bin", "docker")
	framework.ExpectNoError(err)

	h.wsA = h.newWorkspace(ctx, "gw-route-a")
	h.wsB = h.newWorkspace(ctx, "gw-route-b")
	h.wsL = h.newWorkspace(ctx, "gw-lifecycle")

	h.addr = gwFreePort()
	_, err = h.gw(ctx, "configure", "--listen", h.addr, "--advertise-host", "127.0.0.1")
	framework.ExpectNoError(err)
	bootstrap := h.grant(ctx, h.wsA, newGwKey(), "bootstrap")
	_, err = h.gw(ctx, "start")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(h.stopWorker)

	var cfg gatewaycmd.ClientConfig
	h.gwInto(ctx, &cfg, "config", bootstrap.ID)
	h.alias = cfg.HostKeyAlias
	h.fingerprint = cfg.Fingerprint
	h.knownHosts = filepath.Join(filepath.Dir(h.home), "known_hosts")
	framework.ExpectNoError(os.WriteFile(h.knownHosts, []byte(cfg.KnownHostLine+"\n"), 0o600))
}

// isolateUserHome points HOME at a private directory, so that `devsy up` adds
// its ssh host entries there and not to the real ~/.ssh/config. Docker keeps
// reading its own configuration.
func isolateUserHome(devsyHome string) {
	ginkgo.GinkgoHelper()
	if orig, err := os.UserHomeDir(); err == nil && os.Getenv("DOCKER_CONFIG") == "" {
		framework.SetEnvForSpec("DOCKER_CONFIG", filepath.Join(orig, ".docker"))
	}
	userHome := filepath.Join(filepath.Dir(devsyHome), "user")
	framework.ExpectNoError(os.MkdirAll(userHome, 0o700))
	framework.SetEnvForSpec("HOME", userHome)
}
