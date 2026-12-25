package up

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootful-config"),
	func() {
		withPodmanSuite(rootfulPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			env.registerConfigurationSpecs(nil)
		})
	},
)

// rootfulSSHProbe counts SSH probe timeouts against the rootful podman runtime.
type rootfulSSHProbe struct {
	dockerCommand       string
	consecutiveTimeouts int
}

// failure classifies a failed SSH probe. It stops the wait only when the
// runtime is unavailable, either reported directly or found unhealthy after
// two consecutive timeouts.
func (p *rootfulSSHProbe) failure(ctx, probeCtx context.Context, err error) (bool, error) {
	if errors.Is(err, docker.ErrRuntimeUnavailable) {
		return false, gomega.StopTrying("SSH_RUNTIME_UNAVAILABLE").Wrap(err)
	}
	if !errors.Is(probeCtx.Err(), context.DeadlineExceeded) || ctx.Err() != nil {
		p.consecutiveTimeouts = 0
		return false, nil
	}
	p.consecutiveTimeouts++
	if p.consecutiveTimeouts == 2 {
		p.consecutiveTimeouts = 0
		healthErr := checkRootfulRuntimeHealth(ctx, p.dockerCommand)
		if errors.Is(healthErr, docker.ErrRuntimeUnavailable) {
			return false, gomega.StopTrying("SSH_RUNTIME_UNAVAILABLE").Wrap(healthErr)
		}
	}

	return false, nil
}

func checkRootfulRuntimeHealth(ctx context.Context, dockerCommand string) error {
	healthCtx, healthCancel := context.WithTimeout(ctx, 10*time.Second)
	defer healthCancel()
	helper := &docker.DockerHelper{DockerCommand: dockerCommand}

	return helper.CheckRuntimeHealth(healthCtx)
}

func eventuallySSH(f *framework.Framework, ctx context.Context, workspace, command string) string {
	const (
		sshReadinessProbeTimeout   = 8 * time.Second
		sshReadinessOverallTimeout = 60 * time.Second
		sshReadinessPollInterval   = 2 * time.Second
	)
	var output string
	probe := &rootfulSSHProbe{
		dockerCommand: filepath.Join(f.DevsyBinDir, podmanRootfulWrapperName),
	}
	gomega.Eventually(func() (bool, error) {
		probeCtx, cancel := context.WithTimeout(ctx, sshReadinessProbeTimeout)
		defer cancel()
		out, err := f.DevsySSHOnce(probeCtx, workspace, command)
		if err != nil {
			return probe.failure(ctx, probeCtx, err)
		}
		output = strings.TrimSpace(out)

		return true, nil
	}).WithTimeout(sshReadinessOverallTimeout).WithPolling(sshReadinessPollInterval).Should(gomega.BeTrue())

	return output
}
