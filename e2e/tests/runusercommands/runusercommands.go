package runusercommands

import (
	"context"
	"os"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	workspaceFolderFlag = "--workspace-folder"
	workspaceCommand    = "workspace"
	execCommand         = "exec"
	replayCommand       = "run-user-commands"
	internalCommand     = "internal"
	catCommand          = "cat"
	lifecycleFile       = "/tmp/lifecycle-test.txt"
)

var _ = ginkgo.Describe(
	"devsy run-user-commands test suite",
	ginkgo.Label(replayCommand),
	ginkgo.Ordered,
	func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
		})

		ginkgo.It(
			"respects the initialize boundary during manual replay",
			func(ctx context.Context) {
				tempDir, f, err := framework.SetupDockerWorkspace(
					"tests/runusercommands/testdata/initialize-boundary", initialDir,
				)
				framework.ExpectNoError(err)
				framework.ExpectNoError(f.DevsyUp(ctx, tempDir, "--wait-for", "postCreateCommand"))
				_, _, err = f.ExecCommandCapture(ctx, []string{
					workspaceCommand, execCommand, workspaceFolderFlag, tempDir,
					"--", "rm", "-f", "/tmp/replay-boundary.txt",
				})
				framework.ExpectNoError(err)
				_, _, err = f.ExecCommandCapture(ctx, []string{
					internalCommand, replayCommand, workspaceFolderFlag, tempDir,
					"--skip-non-blocking-commands",
				})
				framework.ExpectNoError(err)
				_, _, err = f.ExecCommandCapture(ctx, []string{
					workspaceCommand, execCommand, workspaceFolderFlag, tempDir,
					"--", "sh", "-c", "test ! -e /tmp/replay-boundary.txt",
				})
				framework.ExpectNoError(err)

				_, _, err = f.ExecCommandCapture(ctx, []string{
					internalCommand, replayCommand, workspaceFolderFlag, tempDir,
				})
				framework.ExpectNoError(err)
				stdout, _, err := f.ExecCommandCapture(ctx, []string{
					workspaceCommand, execCommand, workspaceFolderFlag, tempDir,
					"--", catCommand, "/tmp/replay-boundary.txt",
				})
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(stdout)).
					To(gomega.Equal("oncreate update postcreate"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It("keeps the default boundary during manual replay", func(ctx context.Context) {
			tempDir, f, err := framework.SetupDockerWorkspace(
				"tests/runusercommands/testdata/lifecycle", initialDir,
			)
			framework.ExpectNoError(err)
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir, "--wait-for", "postCreateCommand"))
			_, _, err = f.ExecCommandCapture(ctx, []string{
				workspaceCommand, execCommand, workspaceFolderFlag, tempDir,
				"--", "rm", "-f", lifecycleFile,
			})
			framework.ExpectNoError(err)
			_, _, err = f.ExecCommandCapture(ctx, []string{
				internalCommand, replayCommand, workspaceFolderFlag, tempDir,
				"--skip-non-blocking-commands",
			})
			framework.ExpectNoError(err)
			stdout, _, err := f.ExecCommandCapture(ctx, []string{
				workspaceCommand, execCommand, workspaceFolderFlag, tempDir,
				"--", catCommand, lifecycleFile,
			})
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(stdout)).To(gomega.Equal("oncreate-ran"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("runs named siblings together and skips later hooks after failure",
			func(ctx context.Context) { replayNamedCommands(ctx, initialDir) },
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It("should execute lifecycle hooks via run-user-commands",
			func(ctx context.Context) {
				tempDir, f, err := framework.SetupDockerWorkspaceAndUp(
					ctx,
					"tests/runusercommands/testdata/lifecycle",
					initialDir,
				)
				framework.ExpectNoError(err)

				_, _, err = f.ExecCommandCapture(ctx, []string{
					internalCommand, replayCommand,
					workspaceFolderFlag, tempDir,
				})
				framework.ExpectNoError(err)

				stdout, _, err := f.ExecCommandCapture(ctx, []string{
					workspaceCommand, execCommand,
					workspaceFolderFlag, tempDir,
					"--", catCommand, lifecycleFile,
				})
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(stdout)).To(gomega.ContainSubstring("oncreate-ran"))
				gomega.Expect(strings.TrimSpace(stdout)).
					To(gomega.ContainSubstring("postcreate-ran"))
			}, ginkgo.SpecTimeout(framework.TimeoutShort()))
	},
)

func replayNamedCommands(ctx context.Context, initialDir string) {
	tempDir, f, err := framework.SetupDockerWorkspace(
		"tests/runusercommands/testdata/named-replay", initialDir,
	)
	framework.ExpectNoError(err)
	framework.ExpectNoError(f.DevsyUp(ctx, tempDir, "--wait-for", "postCreateCommand"))

	stdout, stderr, err := f.ExecCommandCapture(ctx, []string{
		internalCommand, replayCommand, workspaceFolderFlag, tempDir,
		"--remote-env", "DEVSY_TEST_NAMED_REPLAY=1",
	})
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(stdout).To(gomega.ContainSubstring("named replay sibling finished"))
	gomega.Expect(stderr).To(gomega.ContainSubstring("named replay failure"))

	_, _, err = f.ExecCommandCapture(ctx, []string{
		workspaceCommand, execCommand, workspaceFolderFlag, tempDir,
		"--", "sh", "-c", "test ! -e /tmp/devsy-named-replay-later",
	})
	framework.ExpectNoError(err)
}
