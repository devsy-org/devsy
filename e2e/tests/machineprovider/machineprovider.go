package machineprovider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const debugFlag = "--log-level=debug"

var _ = ginkgo.Describe(
	"devsy machine provider test suite",
	ginkgo.Label("machine-provider"),
	ginkgo.Ordered,
	func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
		})

		ginkgo.It("test start / stop / status",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
			func(ctx context.Context) {
				f := framework.NewDefaultFramework(initialDir + "/bin")

				// copy test dir
				tempDir, err := framework.CopyToTempDirWithoutChdir(
					initialDir + "/tests/machineprovider/testdata/machineprovider",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tempDir)

				// create docker provider
				err = f.DevsyProviderAdd(
					ctx,
					filepath.Join(tempDir, "provider.yaml"),
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					err = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
					framework.ExpectNoError(err)
				})

				// wait for devsy workspace to come online (deadline: 30s)
				err = f.DevsyUp(ctx, tempDir, debugFlag)
				framework.ExpectNoError(err)

				// expect workspace
				workspace, err := f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)

				// check status
				status, err := f.DevsyStatus(ctx, tempDir)
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.ToUpper(status.State),
					"RUNNING",
					"workspace status did not match",
				)

				// stop container
				err = f.DevsyStop(ctx, tempDir)
				framework.ExpectNoError(err)

				// check status
				status, err = f.DevsyStatus(ctx, tempDir)
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.ToUpper(status.State),
					"STOPPED",
					"workspace status did not match",
				)

				// wait for devsy workspace to come online (deadline: 30s)
				err = f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				// check if ssh works as it should start the container
				out, err := f.DevsySSH(
					ctx,
					tempDir,
					fmt.Sprintf("cat /workspaces/%s/test.txt", workspace.ID),
				)
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.TrimSpace(out),
					"Test123",
					"workspace content does not match",
				)
			})

		ginkgo.It("test devsy inactivity timeout",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			func(ctx context.Context) {
				f := framework.NewDefaultFramework(initialDir + "/bin")

				// copy test dir
				tempDir, err := framework.CopyToTempDirWithoutChdir(
					initialDir + "/tests/machineprovider/testdata/machineprovider2",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tempDir)

				// create provider
				_ = f.DevsyProviderDelete(ctx, "docker123")
				err = f.DevsyProviderAdd(ctx, filepath.Join(tempDir, "provider.yaml"))
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					err = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
					framework.ExpectNoError(err)
					err = f.DevsyProviderDelete(cleanupCtx, "docker123")
					framework.ExpectNoError(err)
				})

				// wait for devsy workspace to come online (deadline: 30s)
				err = f.DevsyUp(ctx, tempDir, debugFlag, "--daemon-interval=3s")
				framework.ExpectNoError(err)

				// check status
				status, err := f.DevsyStatus(ctx, tempDir, "--container-status=false")
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.ToUpper(status.State),
					"RUNNING",
					"workspace status did not match",
				)

				// stop container
				err = f.DevsyStop(ctx, tempDir)
				framework.ExpectNoError(err)

				// check status
				status, err = f.DevsyStatus(ctx, tempDir, "--container-status=false")
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.ToUpper(status.State),
					"STOPPED",
					"workspace status did not match",
				)

				// wait for devsy workspace to come online (deadline: 30s)
				err = f.DevsyUp(ctx, tempDir, "--daemon-interval=3s")
				framework.ExpectNoError(err)

				// check status
				status, err = f.DevsyStatus(ctx, tempDir, "--container-status=false")
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.ToUpper(status.State),
					"RUNNING",
					"workspace status did not match",
				)

				// wait until workspace is stopped again
				gomega.Eventually(func() string {
					status, err := f.DevsyStatus(ctx, tempDir, "--container-status=false")
					framework.ExpectNoError(err)
					return strings.ToUpper(status.State)
				}, time.Minute*2, time.Second*2).Should(
					gomega.Equal("STOPPED"),
					"machine did not shutdown in time",
				)
			})

		ginkgo.It("test shutdownAction none suppresses inactivity timeout",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			func(ctx context.Context) {
				f := framework.NewDefaultFramework(initialDir + "/bin")

				// copy test dir - uses devcontainer.json with shutdownAction: "none"
				tempDir, err := framework.CopyToTempDirWithoutChdir(
					initialDir + "/tests/machineprovider/testdata/machineprovider3",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tempDir)

				// create provider with a short timeout while leaving startup headroom
				_ = f.DevsyProviderDelete(ctx, "docker123")
				err = f.DevsyProviderAdd(ctx, filepath.Join(tempDir, "provider.yaml"))
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					err = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
					framework.ExpectNoError(err)
					err = f.DevsyProviderDelete(cleanupCtx, "docker123")
					framework.ExpectNoError(err)
				})

				// wait for devsy workspace to come online
				err = f.DevsyUp(ctx, tempDir, debugFlag, "--daemon-interval=3s")
				framework.ExpectNoError(err)

				// check initial status
				status, err := f.DevsyStatus(ctx, tempDir, "--container-status=false")
				framework.ExpectNoError(err)
				framework.ExpectEqual(
					strings.ToUpper(status.State),
					"RUNNING",
					"workspace status did not match",
				)

				// stop and restart to trigger timeout monitor path
				err = f.DevsyStop(ctx, tempDir)
				framework.ExpectNoError(err)

				err = f.DevsyUp(ctx, tempDir, "--daemon-interval=3s")
				framework.ExpectNoError(err)

				// Verify workspace stays running past the 30s timeout and its 10s ticker.
				gomega.Consistently(func() string {
					status, err := f.DevsyStatus(ctx, tempDir, "--container-status=false")
					framework.ExpectNoError(err)
					return strings.ToUpper(status.State)
				}, 50*time.Second, 2*time.Second).Should(
					gomega.Equal("RUNNING"),
					"workspace should stay running when shutdownAction is none",
				)
			})

		ginkgo.It("test machine profile and expiry",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			func(ctx context.Context) {
				f := framework.NewDefaultFramework(initialDir + "/bin")

				tempDir, err := framework.CopyToTempDirWithoutChdir(
					initialDir + "/tests/machineprovider/testdata/machineprovider4",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tempDir)
				machines := ginkgo.GinkgoT().TempDir()

				_ = f.DevsyProviderDelete(ctx, "docker123")
				err = f.DevsyProviderAdd(ctx, filepath.Join(tempDir, "provider.yaml"))
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
					err = f.DevsyProviderDelete(cleanupCtx, "docker123")
					framework.ExpectNoError(err)
				})

				err = f.DevsyUp(ctx, tempDir,
					"--provider-option", "LOCATION="+machines,
					"--machine-profile", "large",
					"--expires-after", "1s",
				)
				framework.ExpectNoError(err)

				types, err := filepath.Glob(filepath.Join(machines, "*", "type.txt"))
				framework.ExpectNoError(err)
				gomega.Expect(types).To(gomega.HaveLen(1))
				machineType, err := os.ReadFile(types[0])
				framework.ExpectNoError(err)
				framework.ExpectEqual(strings.TrimSpace(string(machineType)), "type-large")

				pruneExpired(ctx, f, tempDir)
				status, err := f.DevsyStatus(ctx, tempDir, "--container-status=false")
				framework.ExpectNoError(err)
				framework.ExpectEqual(strings.ToUpper(status.State), "STOPPED")

				err = f.DevsyUp(ctx, tempDir, "--expires-after", "1s", "--on-expiry", "delete")
				framework.ExpectNoError(err)

				pruneExpired(ctx, f, tempDir)
				workspaces, err := f.DevsyListParsed(ctx)
				framework.ExpectNoError(err)
				for _, entry := range workspaces {
					gomega.Expect(entry.Provider.Name).NotTo(gomega.Equal("docker123"))
				}
				gomega.Expect(types[0]).NotTo(gomega.BeAnExistingFile())
			})
	},
)

func pruneExpired(ctx context.Context, f *framework.Framework, dir string) {
	workspace, err := f.FindWorkspace(ctx, dir)
	framework.ExpectNoError(err)
	gomega.Expect(workspace.ExpiresAt).NotTo(gomega.BeNil())
	gomega.Eventually(time.Now).
		WithTimeout(10 * time.Second).
		Should(gomega.BeTemporally(">", workspace.ExpiresAt.Time))

	err = f.ExecCommandStdout(ctx, []string{"workspace", "prune", "--expired"})
	framework.ExpectNoError(err)
}
