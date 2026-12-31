package up

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/devsy-org/devsy/e2e/framework"
	docker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	dockerValue = "docker"
	imageCat    = "/bin/cat"
)

type localBuildInputs struct {
	copySource string
	addSource  string
	manifest   string
	metadata   string
}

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
			"uses the Dockerfile-specific ignore rules when building with a local Feature",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-feature-ignore-rules",
					initialDir,
					f,
				)
				framework.ExpectNoError(err)

				feature := filepath.Join(
					initialDir,
					"tests",
					"up",
					"testdata",
					"docker-overlay-features",
					"features",
					"base-feature",
				)
				err = os.CopyFS(
					filepath.Join(tempDir, ".devcontainer", "base-feature"),
					os.DirFS(feature),
				)
				framework.ExpectNoError(err)

				image := "devsy-e2e-feature-ignore:" + filepath.Base(tempDir)
				err = f.DevsyBuild(
					ctx,
					tempDir,
					names.Flag(names.SkipPush),
					names.Flag(names.ImageName),
					image,
					names.Flag(names.NoLockfile),
					names.Flag(names.ForceBuild),
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func(ctx context.Context) error {
					return dockerHelper.Run(
						ctx,
						[]string{compatibilityImageCommand, "rm", image},
						docker.Streams{},
					)
				})

				const checkImage = `
					test -f /tmp/base-feature-installed || { echo 'local Feature did not install' >&2; exit 1; }
					test ! -e /src/input.txt || { echo 'unexpected /src/input.txt in the image' >&2; exit 1; }
					test ! -e /src/.devsy-internal/Dockerfile-with-features.dockerignore || exit 1
					cat /src/root-only.txt
				`
				var stdout, stderr bytes.Buffer
				err = dockerHelper.Run(ctx, []string{
					dockerRunCommand,
					"--rm",
					"--pull=never",
					"--network=none",
					"--entrypoint",
					"sh",
					image,
					"-c",
					checkImage,
				}, docker.Streams{Stdout: &stdout, Stderr: &stderr})
				framework.ExpectNoError(err, "checking the built image: %s", stderr.String())
				framework.ExpectEqual(
					stdout.String(),
					"included by the Dockerfile-specific rules\n",
				)
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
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
						imageCat,
						"/scripts/alias.sh",
					},
					docker.Streams{Stdout: &copied},
				)
				framework.ExpectNoError(err)
				gomega.Expect(copied.String()).To(gomega.Equal("alias yr='date +%Y'"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.DescribeTable(
			"refreshes copied Git metadata",
			func(ctx context.Context, recipe string) {
				dir, err := setupWorkspace(
					"tests/up/testdata/docker-dockerfile-buildcontext", initialDir, f,
				)
				framework.ExpectNoError(err)
				content := "FROM ghcr.io/devsy-org/test-images/base:ubuntu\n" + recipe + "\n"
				framework.ExpectNoError(
					os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(content), 0o600),
				)
				gitDir := filepath.Join(dir, ".git")
				framework.ExpectNoError(os.Mkdir(gitDir, 0o750))
				for _, branch := range []string{"first", "second"} {
					head := "ref: refs/heads/" + branch + "\n"
					framework.ExpectNoError(
						os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(head), 0o600),
					)
					framework.ExpectNoError(f.DevsyUpRecreate(ctx, dir))
					workspace, err := f.FindWorkspace(ctx, dir)
					framework.ExpectNoError(err)
					labels := []string{pkgconfig.DevcontainerIDLabel + "=" + workspace.UID}
					container, err := dockerHelper.FindDevContainer(ctx, labels)
					framework.ExpectNoError(err)
					var out bytes.Buffer
					args := []string{
						compatibilityExecCommand, container.ID, imageCat, "/app/.git/HEAD",
					}
					streams := docker.Streams{Stdout: &out, Stderr: ginkgo.GinkgoWriter}
					framework.ExpectNoError(dockerHelper.Run(ctx, args, streams))
					gomega.Expect(out.String()).To(gomega.Equal(head))
				}
			},
			ginkgo.Entry(
				"Git metadata from the context",
				"COPY . /app/",
				ginkgo.SpecTimeout(framework.TimeoutLong()),
			),
			ginkgo.Entry(
				"Git metadata through an argument",
				"ARG SRC=.git/HEAD\nCOPY $SRC /app/.git/HEAD",
				ginkgo.SpecTimeout(framework.TimeoutLong()),
			),
		)

		ginkgo.DescribeTable(
			"rebuilds after edits to local COPY and ADD sources",
			func(ctx context.Context, inputs localBuildInputs) {
				manifest, metadata := inputs.manifest, inputs.metadata
				dir, err := setupWorkspace(
					"tests/up/testdata/docker-dockerfile-buildcontext", initialDir, f,
				)
				framework.ExpectNoError(err)
				write := func(name, value string) {
					ginkgo.GinkgoHelper()
					framework.ExpectNoError(
						os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600),
					)
				}
				if folder := filepath.Dir(manifest); folder != "." {
					framework.ExpectNoError(os.MkdirAll(filepath.Join(dir, folder), 0o750))
					framework.ExpectNoError(os.Symlink(folder, filepath.Join(dir, "current")))
				}
				write("Dockerfile", fmt.Sprintf(`FROM ghcr.io/devsy-org/test-images/base:ubuntu
COPY %s /app/
ADD %s /app/
`, inputs.copySource, inputs.addSource))
				write(manifest, "first")
				write(metadata, "old")
				framework.ExpectNoError(f.DevsyUp(ctx, dir))
				workspace, err := f.FindWorkspace(ctx, dir)
				framework.ExpectNoError(err)
				labels := []string{pkgconfig.DevcontainerIDLabel + "=" + workspace.UID}
				check := func(want string) {
					ginkgo.GinkgoHelper()
					container, err := dockerHelper.FindDevContainer(ctx, labels)
					framework.ExpectNoError(err)
					var out bytes.Buffer
					err = dockerHelper.Run(ctx, []string{
						compatibilityExecCommand,
						container.ID,
						imageCat,
						"/app/" + filepath.Base(manifest),
						"/app/" + metadata,
					}, docker.Streams{Stdout: &out, Stderr: ginkgo.GinkgoWriter})
					framework.ExpectNoError(err)
					gomega.Expect(out.String()).To(gomega.Equal(want))
				}
				check("firstold")
				write(manifest, "second")
				framework.ExpectNoError(f.DevsyUpRecreate(ctx, dir))
				check("secondold")
				write(metadata, "new")
				framework.ExpectNoError(f.DevsyUpRecreate(ctx, dir))
				check("secondnew")
			},
			ginkgo.Entry("quoted sources", localBuildInputs{
				copySource: `"manifest"`, addSource: "'metadata'",
				manifest: "manifest", metadata: "metadata",
			}, ginkgo.SpecTimeout(framework.TimeoutLong())),
			ginkgo.Entry("linked wildcard and local ADD", localBuildInputs{
				copySource: "current/*.json", addSource: "git@local.txt",
				manifest: "packages/v1/manifest.json", metadata: "git@local.txt",
			}, ginkgo.SpecTimeout(framework.TimeoutLong())),
		)

		ginkgo.It(
			"should rebuild image when a copied file mode changes",
			func(ctx context.Context) {
				if runtime.GOOS == "windows" {
					ginkgo.Skip("requires POSIX file modes")
				}

				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-dockerfile-buildcontext",
					initialDir,
					f,
				)
				framework.ExpectNoError(err)

				scriptPath := filepath.Join(tempDir, "scripts", "alias.sh")
				info, err := os.Stat(scriptPath)
				framework.ExpectNoError(err)
				mode := info.Mode().Perm() &^ 0o111
				framework.ExpectNoError(os.Chmod(scriptPath, mode))
				framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

				workspace, err := f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)
				labels := []string{
					fmt.Sprintf("%s=%s", pkgconfig.DevcontainerIDLabel, workspace.UID),
				}
				container, err := dockerHelper.FindDevContainer(ctx, labels)
				framework.ExpectNoError(err)
				image := container.Config.LegacyImage
				gomega.Expect(image).NotTo(gomega.BeEmpty())
				framework.ExpectNoError(dockerHelper.Run(ctx, []string{
					compatibilityExecCommand, container.ID, "sh", "-c",
					"test -f /scripts/alias.sh && test ! -x /scripts/alias.sh",
				}, docker.Streams{}))

				framework.ExpectNoError(os.Chmod(scriptPath, mode|0o100))
				err = f.DevsyUp(ctx, tempDir, debugFlag, names.Flag(names.Recreate))
				framework.ExpectNoError(err)
				container, err = dockerHelper.FindDevContainer(ctx, labels)
				framework.ExpectNoError(err)
				gomega.Expect(container.Config.LegacyImage).NotTo(gomega.BeEmpty())
				gomega.Expect(container.Config.LegacyImage).NotTo(gomega.Equal(image))
				framework.ExpectNoError(dockerHelper.Run(ctx, []string{
					compatibilityExecCommand, container.ID, "sh", "-c", "test -x /scripts/alias.sh",
				}, docker.Streams{}))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"should rebuild image when a copied symlink is retargeted or an empty directory is added",
			func(ctx context.Context) {
				if runtime.GOOS != osLinux {
					ginkgo.Skip("requires Linux Docker")
				}

				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-dockerfile-buildcontext",
					initialDir,
					f,
				)
				framework.ExpectNoError(err)

				scriptsDir := filepath.Join(tempDir, "scripts")
				const firstTarget, secondTarget = "first", "second"
				contents := []byte("same contents\n")
				for _, target := range []string{firstTarget, secondTarget} {
					file := filepath.Join(scriptsDir, target)
					framework.ExpectNoError(os.WriteFile(file, contents, 0o600))
				}
				link := filepath.Join(scriptsDir, "current")
				framework.ExpectNoError(os.Symlink(firstTarget, link))
				framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

				workspace, err := f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)
				labels := []string{
					fmt.Sprintf("%s=%s", pkgconfig.DevcontainerIDLabel, workspace.UID),
				}
				checkScripts := func(wantTarget, directoryCheck string) {
					ginkgo.GinkgoHelper()
					container, err := dockerHelper.FindDevContainer(ctx, labels)
					framework.ExpectNoError(err)
					var stderr bytes.Buffer
					err = dockerHelper.Run(ctx, []string{
						compatibilityExecCommand, container.ID, "sh", "-xc",
						`test "$(readlink /scripts/current)" = "$1" && ` + directoryCheck,
						"check-scripts", wantTarget,
					}, docker.Streams{Stderr: &stderr})
					framework.ExpectNoError(err, "checking /scripts: %s", stderr.String())
				}

				const directoryAbsent = "test ! -e /scripts/empty"
				checkScripts(firstTarget, directoryAbsent)

				ginkgo.By("Retargeting the copied symlink to an equal file")
				framework.ExpectNoError(os.Remove(link))
				framework.ExpectNoError(os.Symlink(secondTarget, link))
				framework.ExpectNoError(
					f.DevsyUp(ctx, tempDir, debugFlag, names.Flag(names.Recreate)),
				)
				checkScripts(secondTarget, directoryAbsent)

				ginkgo.By("Adding an empty directory without changing the symlink")
				framework.ExpectNoError(os.Mkdir(filepath.Join(scriptsDir, "empty"), 0o750))
				framework.ExpectNoError(
					f.DevsyUp(ctx, tempDir, debugFlag, names.Flag(names.Recreate)),
				)
				checkScripts(
					secondTarget,
					`test "$(find /scripts/empty -type d -empty)" = /scripts/empty`,
				)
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
