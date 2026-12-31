//go:build linux || darwin || unix

package up

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/docker/docker/api/types/container"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	composeOwnerGuidance   = "choose a distinct Compose project name"
	composeInspectGuidance = "inspect Compose project"
)

func writeComposeCollisionWorkspace(project, service string) string {
	dir, err := framework.CreateTempDir()
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(os.RemoveAll, dir)
	writeComposeCollisionConfig(dir, service)
	writeComposeCollisionFile(dir, "compose.yaml", project)
	return dir
}

func writeComposeCollisionConfig(dir, service string) {
	devcontainer := fmt.Sprintf(`{
		"dockerComposeFile":["compose.yaml"],"service":%q,"runServices":[%q],"workspaceFolder":"/workspaces"
	}`, service, service)
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(devcontainer), 0o600),
	)
}

func writeComposeCollisionFile(dir, filename, project string) {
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
		os.WriteFile(filepath.Join(dir, filename), []byte(composeFile), 0o600),
	)
}

func (tc *testContext) startPartialCompose(ctx context.Context) *provider.Workspace {
	project := fmt.Sprintf("partial-%d", time.Now().UnixNano())
	dir := writeComposeCollisionWorkspace(project, "app")
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, project, "--force")
	args := []string{"-f", filepath.Join(dir, "compose.yaml"), "down", "--timeout", "1"}
	ginkgo.DeferCleanup(tc.composeHelper.Run, args, docker.Streams{})
	framework.ExpectNoError(tc.f.DevsyUp(ctx, dir, "--id", project))
	owner, err := tc.f.FindWorkspace(ctx, project)
	framework.ExpectNoError(err)
	return owner
}

func (tc *testContext) removeComposePrimary(
	ctx context.Context,
	owner *provider.Workspace,
) *container.InspectResponse {
	app, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)
	ids, err := tc.findComposeContainer(ctx, owner.UID, "helper")
	framework.ExpectNoError(err)
	helper, err := tc.inspectContainer(ctx, ids)
	framework.ExpectNoError(err)
	framework.ExpectNoError(
		tc.dockerHelper.Run(ctx, []string{"rm", "-f", app.ID}, docker.Streams{}),
	)
	return helper
}

func (tc *testContext) verifyComposeOrphan(ctx context.Context) {
	owner := tc.startPartialCompose(ctx)
	dir := owner.Source.LocalFolder
	file := filepath.Join(dir, "compose.yaml")
	ginkgo.DeferCleanup(writeComposeCollisionFile, dir, "compose.yaml", owner.ID)
	ids, err := tc.findComposeContainer(ctx, owner.UID, "helper")
	framework.ExpectNoError(err)
	orphan, err := tc.inspectContainer(ctx, ids)
	framework.ExpectNoError(err)
	appOnly := fmt.Sprintf(`name: %s
services:
  app:
    image: ghcr.io/devsy-org/test-images/base:ubuntu
`, owner.ID)
	framework.ExpectNoError(os.WriteFile(file, []byte(appOnly), 0o600))
	args := []string{cmdWorkspace, composeSecretDeleteCommand, owner.ID}
	out, stderr, err := tc.f.ExecCommandCapture(ctx, args)
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(out + stderr).To(gomega.ContainSubstring("still has containers"))
	_, err = tc.f.FindWorkspace(ctx, owner.ID)
	framework.ExpectNoError(err)
	current, err := tc.inspectContainer(ctx, ids)
	framework.ExpectNoError(err)
	gomega.Expect(current.State.StartedAt).To(gomega.Equal(orphan.State.StartedAt))
	gomega.Expect(current.State.Running).To(gomega.BeTrue())
	framework.ExpectNoError(
		tc.dockerHelper.Run(ctx, []string{"rm", "-f", orphan.ID}, docker.Streams{}),
	)
	framework.ExpectNoError(tc.f.DevsyWorkspaceDelete(ctx, owner.ID))
}

func (tc *testContext) verifyComposeProjectSwitch(ctx context.Context) {
	owner := tc.startPartialCompose(ctx)
	helper := tc.removeComposePrimary(ctx, owner)
	dir := owner.Source.LocalFolder
	file := filepath.Join(dir, ".devcontainer.json")
	ginkgo.DeferCleanup(writeComposeCollisionFile, dir, "compose.yaml", owner.ID)
	writeComposeCollisionFile(dir, "compose.yaml", owner.ID+"-new")
	check := func() {
		for _, args := range [][]string{nil, {names.Flag(names.Recreate)}} {
			out, stderr, err := tc.f.DevsyUpStreams(ctx, owner.ID, args...)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(out + stderr).To(gomega.ContainSubstring(composeInspectGuidance))
			saved, err := provider.LoadWorkspaceResult(owner.Context, owner.ID)
			framework.ExpectNoError(err)
			gomega.Expect(saved).NotTo(gomega.BeNil())
			gomega.Expect(saved.ContainerDetails).NotTo(gomega.BeNil())
			gomega.Expect(saved.ContainerDetails.Config.Labels[pkgconfig.ComposeProjectLabel]).
				To(gomega.Equal(owner.ID))
			current, err := tc.inspectContainer(ctx, []string{helper.ID})
			framework.ExpectNoError(err)
			gomega.Expect(current.State.StartedAt).To(gomega.Equal(helper.State.StartedAt))
			gomega.Expect(current.State.Running).To(gomega.BeTrue())
		}
	}
	check()
	image := `{"image":"ghcr.io/devsy-org/test-images/base:ubuntu"}`
	framework.ExpectNoError(os.WriteFile(file, []byte(image), 0o600))
	check()
	writeComposeCollisionConfig(dir, "app")
	writeComposeCollisionFile(dir, "compose.yaml", owner.ID)
	framework.ExpectNoError(tc.f.DevsyUp(ctx, owner.ID, names.Flag(names.Recreate)))
	app, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)
	gomega.Expect(app.State.Running).To(gomega.BeTrue())
	framework.ExpectNoError(tc.f.DevsyWorkspaceDelete(ctx, owner.ID))
}

func (tc *testContext) verifyPartialComposeRetry(ctx context.Context) {
	helper := tc.removeComposePrimary(ctx, tc.startPartialCompose(ctx))
	project := helper.Config.Labels[pkgconfig.ComposeProjectLabel]
	for _, running := range []bool{true, false} {
		if !running {
			framework.ExpectNoError(tc.dockerHelper.Stop(ctx, helper.ID))
		}
		out, stderr, err := tc.f.ExecCommandCapture(ctx, []string{cmdWorkspace, "delete", project})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(out + stderr).To(gomega.ContainSubstring(composeInspectGuidance))
		_, err = tc.f.FindWorkspace(ctx, project)
		framework.ExpectNoError(err)
		current, err := tc.inspectContainer(ctx, []string{helper.ID})
		framework.ExpectNoError(err)
		gomega.Expect(current.State.Running).To(gomega.Equal(running))
		gomega.Expect(current.State.StartedAt).To(gomega.Equal(helper.State.StartedAt))
	}
	framework.ExpectNoError(tc.dockerHelper.Remove(ctx, helper.ID))
	framework.ExpectNoError(tc.f.DevsyWorkspaceDelete(ctx, project))
	_, err := tc.f.FindWorkspace(ctx, project)
	gomega.Expect(err).To(gomega.HaveOccurred())
}

func (tc *testContext) verifyPartialComposeVolumes(ctx context.Context) {
	helper := tc.removeComposePrimary(ctx, tc.startPartialCompose(ctx))
	project := helper.Config.Labels[pkgconfig.ComposeProjectLabel]
	volume := project + "-data"
	label := pkgconfig.ComposeProjectLabel + "=" + project
	run := func(args ...string) error {
		return tc.dockerHelper.Run(ctx, args, docker.Streams{})
	}
	framework.ExpectNoError(run("volume", "create", "--label", label, volume))
	ginkgo.DeferCleanup(tc.dockerHelper.DeleteVolume, volume)
	framework.ExpectNoError(run("rm", "-f", helper.ID))
	args := []string{
		cmdWorkspace,
		composeSecretDeleteCommand,
		project,
		names.Flag(names.RemoveVolumes),
	}
	out, stderr, err := tc.f.ExecCommandCapture(ctx, args)
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(out + stderr).To(gomega.ContainSubstring("retry without --remove-volumes"))
	_, err = tc.f.FindWorkspace(ctx, project)
	framework.ExpectNoError(err)
	framework.ExpectNoError(run("volume", "inspect", volume))
	framework.ExpectNoError(tc.dockerHelper.DeleteVolume(ctx, volume))
	framework.ExpectNoError(
		tc.f.DevsyWorkspaceDelete(ctx, project, names.Flag(names.RemoveVolumes)),
	)
}

func (tc *testContext) verifyPartialLimitedCompose(ctx context.Context) {
	owner := tc.startPartialCompose(ctx)
	_, stderr, err := tc.f.ExecCommandCapture(ctx, []string{
		cmdWorkspace, "limit", owner.ID, "--allow-host", "example.com",
	})
	framework.ExpectNoError(err, "%s", stderr)
	helper := tc.removeComposePrimary(ctx, owner)
	out, stderr, err := tc.f.ExecCommandCapture(ctx, []string{
		cmdWorkspace, composeSecretDeleteCommand, owner.ID, names.Flag(names.RemoveVolumes),
	})
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(out + stderr).To(gomega.ContainSubstring(composeInspectGuidance))
	_, err = tc.f.FindWorkspace(ctx, owner.ID)
	framework.ExpectNoError(err)
	current, err := tc.inspectContainer(ctx, []string{helper.ID})
	framework.ExpectNoError(err)
	gomega.Expect(current.State.Running).To(gomega.BeTrue())
	gomega.Expect(current.State.StartedAt).To(gomega.Equal(helper.State.StartedAt))
	framework.ExpectNoError(
		tc.dockerHelper.Run(ctx, []string{"rm", "-f", helper.ID}, docker.Streams{}),
	)
	framework.ExpectNoError(tc.f.DevsyWorkspaceDelete(ctx, owner.ID))
}

func (tc *testContext) verifyPartialComposeForce(ctx context.Context) {
	helper := tc.removeComposePrimary(ctx, tc.startPartialCompose(ctx))
	project := helper.Config.Labels[pkgconfig.ComposeProjectLabel]
	framework.ExpectNoError(tc.f.DevsyWorkspaceDelete(ctx, project, "--force"))
	_, err := tc.f.FindWorkspace(ctx, project)
	gomega.Expect(err).To(gomega.HaveOccurred())
	current, err := tc.inspectContainer(ctx, []string{helper.ID})
	framework.ExpectNoError(err)
	gomega.Expect(current.State.Running).To(gomega.BeTrue())
	gomega.Expect(current.State.StartedAt).To(gomega.Equal(helper.State.StartedAt))
}

func (tc *testContext) verifyComposeReplacementRetry(ctx context.Context) {
	project := fmt.Sprintf("replace-%d", time.Now().UnixNano())
	dir := writeComposeCollisionWorkspace(project, "app")
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, project)
	framework.ExpectNoError(tc.f.DevsyUp(ctx, dir, "--id", project, "--ssh-configure=false"))
	owner, err := provider.LoadWorkspaceConfig(pkgconfig.DefaultContext, project)
	framework.ExpectNoError(err)
	original, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)
	origin, err := provider.GetWorkspaceAgentDir(owner.Context, project)
	framework.ExpectNoError(err)
	record := filepath.Join(origin, provider.WorkspaceConfigFile)
	replacement := *owner
	replacement.UID = encoding.CreateNewUID(owner.Context, project)
	framework.ExpectNoError(provider.SaveWorkspaceConfig(&replacement))
	ginkgo.DeferCleanup(func() {
		saved, err := agent.ParseAgentWorkspaceInfo(record)
		if err == nil && saved.Workspace.UID == owner.UID {
			framework.ExpectNoError(provider.SaveWorkspaceConfig(owner))
		}
	})

	file := filepath.Join(dir, "compose.yaml")
	moved := file + ".moved"
	framework.ExpectNoError(os.Rename(file, moved))
	upErr := tc.f.DevsyUp(ctx, dir, "--id", project)
	framework.ExpectNoError(os.Rename(moved, file))
	gomega.Expect(upErr).To(gomega.HaveOccurred())
	saved, err := agent.ParseAgentWorkspaceInfo(record)
	framework.ExpectNoError(err)
	gomega.Expect(saved.Workspace.UID).To(gomega.Equal(owner.UID))

	framework.ExpectNoError(tc.f.DevsyUp(ctx, dir, "--id", project))
	current, err := tc.getAppContainer(ctx, &replacement)
	framework.ExpectNoError(err)
	gomega.Expect(current.ID).NotTo(gomega.Equal(original.ID))
	gomega.Expect(current.State.Running).To(gomega.BeTrue())
	saved, err = agent.ParseAgentWorkspaceInfo(record)
	framework.ExpectNoError(err)
	gomega.Expect(saved.Workspace.UID).To(gomega.Equal(replacement.UID))
}

func (tc *testContext) verifyComposeDeleteRetry(ctx context.Context) {
	project := fmt.Sprintf("retry-%d", time.Now().UnixNano())
	dir := writeComposeCollisionWorkspace(project, "app")
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, project)
	framework.ExpectNoError(tc.f.DevsyUp(ctx, dir, "--id", project))
	owner, err := tc.f.FindWorkspace(ctx, project)
	framework.ExpectNoError(err)
	app, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)

	file := filepath.Join(dir, "compose.yaml")
	moved := file + ".moved"
	framework.ExpectNoError(os.Rename(file, moved))
	deleteErr := tc.f.DevsyWorkspaceDelete(ctx, project)
	framework.ExpectNoError(os.Rename(moved, file))
	gomega.Expect(deleteErr).To(gomega.HaveOccurred())
	_, err = tc.f.FindWorkspace(ctx, project)
	framework.ExpectNoError(err)
	current, err := tc.inspectContainer(ctx, []string{app.ID})
	framework.ExpectNoError(err)
	gomega.Expect(current.State.Running).To(gomega.BeTrue())

	framework.ExpectNoError(tc.f.DevsyWorkspaceDelete(ctx, project))
	ids, err := tc.dockerHelper.FindContainer(
		ctx,
		[]string{pkgconfig.ComposeProjectLabel + "=" + project},
	)
	framework.ExpectNoError(err)
	gomega.Expect(ids).To(gomega.BeEmpty())
}

func (tc *testContext) verifyMixedComposeProject(ctx context.Context) {
	project := fmt.Sprintf("mixed-%d", time.Now().UnixNano())
	dir := writeComposeCollisionWorkspace(project, "app")
	ownerID := project + "-owner"
	ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, ownerID)
	framework.ExpectNoError(tc.f.DevsyUp(ctx, dir, "--id", ownerID))
	owner, err := tc.f.FindWorkspace(ctx, ownerID)
	framework.ExpectNoError(err)
	app, err := tc.getAppContainer(ctx, owner)
	framework.ExpectNoError(err)
	contract := app.Config.Labels[pkgconfig.ComposeContractLabel]
	gomega.Expect(contract).To(gomega.ContainSubstring(owner.UID))
	foreign := strings.Replace(contract, owner.UID, project+"-other", 1)
	peer := tc.addComposePeer(ctx, dir, foreign)
	gomega.Expect(peer.Config.Labels[pkgconfig.ComposeProjectLabel]).To(gomega.Equal(project))

	const replacementFile = "replacement.yaml"
	writeComposeCollisionFile(dir, replacementFile, project+"-replacement")
	overlayPath := filepath.Join(dir, "recreate.json")
	overlay := fmt.Sprintf(`{"dockerComposeFile":[%q]}`, replacementFile)
	framework.ExpectNoError(os.WriteFile(overlayPath, []byte(overlay), 0o600))

	for _, args := range [][]string{
		{cmdWorkspace, "stop", ownerID},
		{cmdWorkspace, "delete", ownerID, names.Flag(names.RemoveVolumes)},
		{
			cmdWorkspace, "up", "--trust", flagIDE, ideNone, dir, names.Flag(names.ID), ownerID,
			names.Flag(names.Recreate), names.Flag(names.DevContainerOverlay), overlayPath,
		},
	} {
		out, stderr, err := tc.f.ExecCommandCapture(ctx, args)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(out + stderr).
			To(gomega.ContainSubstring(composeOwnerGuidance))
		for _, original := range []*container.InspectResponse{app, peer} {
			current, err := tc.inspectContainer(ctx, []string{original.ID})
			framework.ExpectNoError(err)
			gomega.Expect(current.State.Running).To(gomega.BeTrue())
			gomega.Expect(current.State.StartedAt).To(gomega.Equal(original.State.StartedAt))
		}
	}
	_, err = tc.f.FindWorkspace(ctx, ownerID)
	framework.ExpectNoError(err)
	framework.ExpectNoError(tc.dockerHelper.Stop(ctx, app.ID))
	out, stderr, err := tc.f.ExecCommandCapture(
		ctx,
		[]string{cmdWorkspace, cmdSSH, ownerID, flagCommand, "true"},
	)
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(out + stderr).
		To(gomega.ContainSubstring(composeOwnerGuidance))
	current, err := tc.inspectContainer(ctx, []string{app.ID})
	framework.ExpectNoError(err)
	gomega.Expect(current.State.Running).To(gomega.BeFalse())
}

func (tc *testContext) addComposePeer(
	ctx context.Context,
	dir, contract string,
) *container.InspectResponse {
	override := filepath.Join(dir, "worker.yaml")
	content := fmt.Sprintf(
		"services:\n  worker:\n    labels:\n      %s: '%s'\n",
		pkgconfig.ComposeContractLabel,
		contract,
	)
	framework.ExpectNoError(os.WriteFile(override, []byte(content), 0o600))
	args := []string{"-f", filepath.Join(dir, "compose.yaml"), "-f", override}
	ginkgo.DeferCleanup(func(cleanup context.Context) {
		framework.ExpectNoError(
			tc.composeHelper.Run(cleanup, append(args, "rm", "-sf", "worker"), docker.Streams{}),
		)
	})
	framework.ExpectNoError(
		tc.composeHelper.Run(ctx, append(args, "up", "-d", "worker"), docker.Streams{}),
	)
	ids, err := tc.dockerHelper.FindContainer(
		ctx,
		[]string{pkgconfig.ComposeContractLabel + "=" + contract},
	)
	framework.ExpectNoError(err)
	peer, err := tc.inspectContainer(ctx, ids)
	framework.ExpectNoError(err)
	return peer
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
		To(gomega.ContainSubstring(composeOwnerGuidance))
}
