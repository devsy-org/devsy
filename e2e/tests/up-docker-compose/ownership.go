//go:build linux || darwin || unix

package up

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/docker/docker/api/types/container"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func writeComposeCollisionWorkspace(project, service string) string {
	dir, err := framework.CreateTempDir()
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(os.RemoveAll, dir)
	devcontainer := fmt.Sprintf(`{
		"dockerComposeFile":["compose.yaml"],"service":%q,"runServices":[%q],"workspaceFolder":"/workspaces"
	}`, service, service)
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(devcontainer), 0o600),
	)
	composeFile := fmt.Sprintf(`name: %s
services:
  app:
    image: ghcr.io/devsy-org/test-images/base:ubuntu
    command: sleep infinity
    depends_on: [helper]
  helper:
    image: ghcr.io/devsy-org/test-images/base:ubuntu
    command: sleep infinity
    labels:
      dev.containers.id: base-ubuntu
  worker:
    image: ghcr.io/devsy-org/test-images/base:ubuntu
    command: sleep infinity
`, project)
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(composeFile), 0o600),
	)
	return dir
}

func (tc *testContext) verifyComposeProjectCollision(ctx context.Context) {
	project := fmt.Sprintf("compose-collision-%d", time.Now().UnixNano())
	contenderDir := writeComposeCollisionWorkspace(project, "app")
	workerDir := writeComposeCollisionWorkspace(project, "worker")
	workerID := project + "-worker"
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, workerID)
	contenderID := project + "-contender"
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, contenderID)
	ownerDir := writeComposeCollisionWorkspace(project, "app")
	ownerID := project + "-owner"
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, ownerID)
	framework.ExpectNoError(tc.f.DevsyUp(ctx, ownerDir, "--id", ownerID))
	owner, err := tc.f.FindWorkspace(ctx, ownerID)
	framework.ExpectNoError(err)
	original, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)
	gomega.Expect(original.Config.Labels[pkgconfig.ComposeProjectLabel]).To(gomega.Equal(project))
	gomega.Expect(original.Config.Labels[pkgconfig.ComposeContractLabel]).NotTo(gomega.BeEmpty())

	framework.ExpectNoError(tc.dockerHelper.Stop(ctx, original.ID))
	stopped, err := tc.inspectContainer(ctx, []string{original.ID})
	framework.ExpectNoError(err)
	gomega.Expect(stopped.State.Status).To(gomega.Equal("exited"))
	args := []string{contenderDir, "--id", contenderID}
	tc.expectComposeCollision(ctx, stopped, args)
	tc.expectComposeCollision(ctx, stopped, append(args, "--recreate"))
	workerArgs := []string{workerDir, "--id", workerID}
	tc.expectComposeCollision(ctx, stopped, workerArgs)

	framework.ExpectNoError(tc.f.DevsyUp(ctx, ownerDir, "--id", ownerID))
	running, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)
	gomega.Expect(running.ID).To(gomega.Equal(original.ID))
	gomega.Expect(running.State.Running).To(gomega.BeTrue())
	tc.expectComposeCollision(ctx, running, append(args, "--recreate"))
	tc.expectComposeCollision(ctx, running, append(workerArgs, "--recreate"))
}

func (tc *testContext) expectComposeCollision(
	ctx context.Context,
	original *container.InspectResponse,
	args []string,
) {
	upArgs := append([]string{cmdWorkspace, "up", "--trust", flagIDE, ideNone}, args...)
	stdout, stderr, err := tc.f.ExecCommandCapture(ctx, upArgs)
	gomega.Expect(err).To(gomega.HaveOccurred())
	current, err := tc.inspectContainer(ctx, []string{original.ID})
	framework.ExpectNoError(err)
	gomega.Expect(current.State.Status).To(gomega.Equal(original.State.Status))
	gomega.Expect(current.State.StartedAt).To(gomega.Equal(original.State.StartedAt))
	gomega.Expect(stdout + stderr).
		To(gomega.ContainSubstring("choose a distinct Compose project name"))
}
