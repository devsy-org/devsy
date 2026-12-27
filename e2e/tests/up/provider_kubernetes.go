package up

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func waitForPodCount(
	ctx context.Context,
	namespace string,
	expected int,
	description string,
) *framework.PodList {
	list := &framework.PodList{}
	gomega.Eventually(func() int {
		//nolint:gosec // e2e harness command by design
		cmd := exec.CommandContext(
			ctx,
			"kubectl",
			"get",
			"pods",
			"-l",
			"devsy.sh/created=true",
			"-o",
			"json",
			"-n",
			namespace,
		)
		stdout, err := cmd.Output()
		if err != nil {
			return -1
		}
		if err := json.Unmarshal(stdout, list); err != nil {
			return -1
		}
		return len(list.Items)
	}, 30*time.Second, 500*time.Millisecond).Should(gomega.Equal(expected), description)
	return list
}

func kubectlValue(ctx context.Context, kind, path string) string {
	//nolint:gosec // e2e harness command by design
	out, err := exec.CommandContext(
		ctx, "kubectl", "get", kind, "-n", "devsy", "-o", "jsonpath="+path,
	).Output()
	framework.ExpectNoError(err)

	return string(out)
}

var _ = ginkgo.Describe(
	"testing up command for kubernetes provider",
	ginkgo.Label("up-provider-kubernetes"),
	func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
		})

		ginkgo.It("applies devcontainer settings to the pod", func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			tempDir := framework.CopyTestdata("tests/up/testdata/kubernetes-settings", initialDir)

			_ = f.DevsyProviderDelete(ctx, "kubernetes")
			err := f.DevsyProviderAdd(ctx, "kubernetes", "-o", "KUBERNETES_NAMESPACE=devsy")
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
				err := f.DevsyProviderDelete(cleanupCtx, "kubernetes")
				framework.ExpectNoError(err)
			})

			err = f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
				err := f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				framework.ExpectNoError(err)
			})

			waitForPodCount(ctx, "devsy", 1, "Expect 1 pod")
			framework.ExpectEqual(
				kubectlValue(ctx, "pod", "{.items[0].spec.shareProcessNamespace}"), "true",
			)
			framework.ExpectEqual(
				kubectlValue(ctx, "pod",
					"{.items[0].spec.containers[0].securityContext.seccompProfile.type}"),
				"Unconfined",
			)
			framework.ExpectEqual(
				kubectlValue(ctx, "pod",
					"{.items[0].spec.containers[0].resources.requests.cpu}"),
				"1",
			)
			framework.ExpectEqual(
				kubectlValue(ctx, "pod",
					"{.items[0].spec.containers[0].resources.requests.memory}"),
				"256Mi",
			)
			framework.ExpectEqual(
				kubectlValue(ctx, "pvc", "{.items[0].spec.resources.requests.storage}"), "12Gi",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("runs devsy in Kubernetes", func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			tempDir := framework.CopyTestdata("tests/up/testdata/kubernetes", initialDir)

			_ = f.DevsyProviderDelete(ctx, "kubernetes")
			err := f.DevsyProviderAdd(ctx, "kubernetes", "-o", "KUBERNETES_NAMESPACE=devsy")
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
				err := f.DevsyProviderDelete(cleanupCtx, "kubernetes")
				framework.ExpectNoError(err)
			})

			// run up
			err = f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, tempDir)

			// check pod is there
			list := waitForPodCount(ctx, "devsy", 1, "Expect 1 pod")
			framework.ExpectEqual(len(list.Items[0].Spec.Containers), 1, "Expect 1 container")
			framework.ExpectEqual(
				list.Items[0].Spec.Containers[0].Image,
				"ghcr.io/devsy-org/test-images/go:1",
				"Expect container image",
			)

			// check if ssh works
			err = f.DevsySSHEchoTestString(ctx, tempDir)
			framework.ExpectNoError(err)

			// check if exec works
			stdout, _, err := f.ExecCommandCapture(ctx, []string{
				cmdWorkspace, compatibilityExecCommand, "--workspace-folder", tempDir,
				"--", "cat", "test_file.txt",
			})
			framework.ExpectNoError(err)
			gomega.Expect(stdout).To(gomega.Equal("test\n"))

			// stop workspace
			err = f.DevsyWorkspaceStop(ctx, tempDir)
			framework.ExpectNoError(err)

			// check pod is gone
			waitForPodCount(ctx, "devsy", 0, "Expect no pods")

			// run up
			err = f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			// check pod is there
			waitForPodCount(ctx, "devsy", 1, "Expect 1 pod")

			// check if ssh works
			err = f.DevsySSHEchoTestString(ctx, tempDir)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))
	},
)
