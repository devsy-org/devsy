package up

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	docker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	dockerValue = "docker"
)

var _ = ginkgo.Describe(
	"testing up command for dockerfile builds",
	ginkgo.Label("up-provider-docker"),
	func() {
		var f *framework.Framework
		var dockerHelper *docker.DockerHelper
		var initialDir string

		ginkgo.BeforeEach(func(ctx context.Context) {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)

			dockerHelper = &docker.DockerHelper{DockerCommand: dockerValue}

			f, err = framework.SetupDockerProvider(initialDir+"/bin", dockerValue)
			framework.ExpectNoError(err)
		})

		ginkgo.It("should start a new workspace with multistage build", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-with-multi-stage-build",
				initialDir,
				f,
			)
			framework.ExpectNoError(err)

			err = f.DevsyUp(ctx, tempDir, debugFlag)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutVeryLong()))

		ginkgo.It(
			"should resolve localWorkspaceFolder variable in dockerfile path",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-localworkspacefolder",
					initialDir,
					f,
				)
				framework.ExpectNoError(err)

				err = f.DevsyUp(ctx, tempDir, debugFlag)
				framework.ExpectNoError(err)
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"should rebuild image when a wildcard exception restores a changed file",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-dockerfile-buildcontext",
					initialDir,
					f,
				)
				framework.ExpectNoError(err)

				err = os.WriteFile(
					filepath.Join(tempDir, ".dockerignore"),
					[]byte("scripts\n!**/alias.sh\n"),
					0o600,
				)
				framework.ExpectNoError(err)
				err = f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				workspace, err := f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)

				container, err := dockerHelper.FindDevContainer(ctx, []string{
					fmt.Sprintf("%s=%s", pkgconfig.DevcontainerIDLabel, workspace.UID),
				})
				framework.ExpectNoError(err)

				image1 := container.Config.LegacyImage

				ginkgo.By("Changing a file within the context")
				scriptPath := filepath.Join(tempDir, "scripts", "alias.sh")

				err = os.WriteFile(scriptPath, []byte("alias yr='date +%Y'"), 0o600)
				framework.ExpectNoError(err)

				ginkgo.By("Starting Devsy again with --recreate")
				err = f.DevsyUp(ctx, tempDir, debugFlag, names.Flag(names.Recreate))
				framework.ExpectNoError(err)

				container, err = dockerHelper.FindDevContainer(ctx, []string{
					fmt.Sprintf("%s=%s", pkgconfig.DevcontainerIDLabel, workspace.UID),
				})
				framework.ExpectNoError(err)

				image2 := container.Config.LegacyImage

				gomega.Expect(image2).ShouldNot(gomega.Equal(image1), "images should be different")
				var copied bytes.Buffer
				err = dockerHelper.Run(
					ctx,
					[]string{
						compatibilityExecCommand,
						container.ID,
						"/bin/cat",
						"/scripts/alias.sh",
					},
					docker.Streams{Stdout: &copied},
				)
				framework.ExpectNoError(err)
				gomega.Expect(copied.String()).To(gomega.Equal("alias yr='date +%Y'"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"should not rebuild image for changes in files mentioned in .dockerignore",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-dockerfile-buildcontext",
					initialDir,
					f,
				)
				framework.ExpectNoError(err)

				// Wait for devsy workspace to come online (deadline: 30s)
				err = f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				workspace, err := f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)

				container, err := dockerHelper.FindDevContainer(ctx, []string{
					fmt.Sprintf("%s=%s", pkgconfig.DevcontainerIDLabel, workspace.UID),
				})
				framework.ExpectNoError(err)

				image1 := container.Config.LegacyImage

				err = os.WriteFile(
					filepath.Join(tempDir, "scripts", "install.sh"),
					[]byte("apt install python"),
					0o600,
				)
				framework.ExpectNoError(err)

				ginkgo.By("Starting Devsy again with --recreate")
				err = f.DevsyUp(ctx, tempDir, debugFlag, names.Flag(names.Recreate))
				framework.ExpectNoError(err)

				container, err = dockerHelper.FindDevContainer(ctx, []string{
					fmt.Sprintf("%s=%s", pkgconfig.DevcontainerIDLabel, workspace.UID),
				})
				framework.ExpectNoError(err)

				image2 := container.Config.LegacyImage

				gomega.Expect(image2).Should(gomega.Equal(image1), "image should be same")
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	},
)
