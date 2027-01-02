package up

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	docker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	devsyconfig "github.com/devsy-org/devsy/pkg/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	attachedSecret   = "ATTACHED_SECRET"
	dockerRunCommand = "run"
)

const envEqualsIsolatedHomeLabel = "env-equals-isolated-home"

var _ = ginkgo.Describe(
	"testing up command for docker customizations",
	ginkgo.Label("up-provider-docker"),
	func() {
		var dtc *dockerTestContext

		ginkgo.BeforeEach(func(ctx context.Context) {
			var err error
			dtc = &dockerTestContext{}
			dtc.initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
			if slices.Contains(
				ginkgo.CurrentSpecReport().Labels(),
				envEqualsIsolatedHomeLabel,
			) {
				homeParent := os.TempDir()
				if runtime.GOOS == osDarwin {
					homeParent = "/tmp"
				}
				home, err := os.MkdirTemp(homeParent, "devsy-e2e-")
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func() {
					framework.ExpectNoError(os.RemoveAll(home))
				})
				devsyconfig.ResetPathManager()
				ginkgo.DeferCleanup(devsyconfig.ResetPathManager)
				framework.SetEnvForSpec(devsyconfig.EnvHome, home)
			}

			dtc.dockerHelper = &docker.DockerHelper{DockerCommand: dockerValue}
			dtc.f, err = framework.SetupDockerProvider(
				filepath.Join(dtc.initialDir, "bin"),
				dockerValue,
			)
			framework.ExpectNoError(err)
		})

		ginkgo.It("existing image", func(ctx context.Context) {
			_, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker")
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("existing running container", func(ctx context.Context) {
			tempDir := framework.CopyTestdata("tests/up/testdata/no-devcontainer", dtc.initialDir)

			err := dtc.dockerHelper.Run(
				ctx,
				[]string{
					dockerRunCommand,
					"-d",
					"--label",
					"devsy-e2e-test-container=true",
					"-w",
					"/workspaces/e2e",
					"ghcr.io/devsy-org/test-images/base:alpine",
					"sleep",
					"infinity",
				},
				docker.Streams{},
			)
			framework.ExpectNoError(err)

			var ids []string
			gomega.Eventually(func() bool {
				ids, err = dtc.dockerHelper.FindContainer(
					ctx,
					[]string{"devsy-e2e-test-container=true"},
				)
				if err != nil || len(ids) != 1 {
					return false
				}
				var containerDetails []container.InspectResponse
				err = dtc.dockerHelper.Inspect(ctx, ids, "container", &containerDetails)
				return err == nil && containerDetails[0].State.Running
			}).WithTimeout(30 * time.Second).WithPolling(1 * time.Second).Should(gomega.BeTrue())

			ginkgo.DeferCleanup(dtc.dockerHelper.Remove, ids[0])
			ginkgo.DeferCleanup(dtc.dockerHelper.Stop, ids[0])
			ginkgo.DeferCleanup(dtc.f.DevsyWorkspaceDelete, tempDir)

			var containerDetails []container.InspectResponse
			err = dtc.dockerHelper.Inspect(ctx, ids, "container", &containerDetails)
			framework.ExpectNoError(err)
			gomega.Expect(containerDetails[0].Config.WorkingDir).To(gomega.Equal("/workspaces/e2e"))

			err = dtc.f.DevsyUp(
				ctx,
				tempDir,
				"--source",
				fmt.Sprintf("container:%s", containerDetails[0].ID),
			)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("variables substitution", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker-variables",
				"--init-env", "CUSTOM_VAR=custom_value",
				"--init-env", "CUSTOM_IMAGE=ghcr.io/devsy-org/test-images/base:alpine")
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			devContainerID, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/dev-container-id.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(devContainerID).NotTo(gomega.BeEmpty())

			containerEnvPath, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/container-env-path.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(containerEnvPath).To(gomega.ContainSubstring("/usr/local/bin"))

			localEnvHome, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/local-env-home.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(localEnvHome).To(gomega.Equal(os.Getenv("HOME")))

			localWorkspaceFolder, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/local-workspace-folder.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(framework.CleanString(localWorkspaceFolder)).
				To(gomega.Equal(framework.CleanString(tempDir)))

			localWorkspaceFolderBasename, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/local-workspace-folder-basename.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(localWorkspaceFolderBasename).To(gomega.Equal(filepath.Base(tempDir)))

			containerWorkspaceFolder, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/container-workspace-folder.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(framework.CleanString(containerWorkspaceFolder)).
				To(gomega.Equal(framework.CleanString(path.Join("/workspaces", filepath.Base(tempDir)))))

			containerWorkspaceFolderBasename, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				"cat $HOME/container-workspace-folder-basename.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(containerWorkspaceFolderBasename).To(gomega.Equal(filepath.Base(tempDir)))

			customVar, err := dtc.execSSHCapture(ctx, workspace.ID, "cat $HOME/custom-var.out")
			framework.ExpectNoError(err)
			gomega.Expect(customVar).To(gomega.Equal("custom_value"))

			customImage, err := dtc.execSSHCapture(ctx, workspace.ID, "cat $HOME/custom-image.out")
			framework.ExpectNoError(err)
			gomega.Expect(customImage).To(gomega.Equal("ghcr.io/devsy-org/test-images/base:alpine"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("variable substitution with defaults", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(
				ctx, "tests/up/testdata/docker-variables-defaults",
			)
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			// Unset var uses simple default
			withDefault, err := dtc.execSSHCapture(
				ctx, workspace.ID,
				"cat $HOME/with-default.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(withDefault).To(
				gomega.Equal("my_default_value"),
			)

			// Unset var uses default containing colons
			colonDefault, err := dtc.execSSHCapture(
				ctx, workspace.ID,
				"cat $HOME/colon-default.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(colonDefault).To(
				gomega.Equal("http://proxy:8080"),
			)

			// Set var ignores default
			setVar, err := dtc.execSSHCapture(
				ctx, workspace.ID,
				"cat $HOME/set-var.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(setVar).To(
				gomega.Equal(os.Getenv("HOME")),
			)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("remoteEnv null unsets variable", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker-remote-env-null")
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			setLine, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				`head -1 $HOME/remote-env-null.out`,
			)
			framework.ExpectNoError(err)
			gomega.Expect(setLine).To(gomega.Equal("SET=hello"))

			unsetLine, err := dtc.execSSHCapture(
				ctx,
				workspace.ID,
				`tail -1 $HOME/remote-env-null.out`,
			)
			framework.ExpectNoError(err)
			gomega.Expect(unsetLine).To(gomega.Equal("UNSET=true"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It(
			"lifecycle hooks preserve equals signs in environment values",
			ginkgo.Label(envEqualsIsolatedHomeLabel),
			func(ctx context.Context) {
				initialConfig, err := devsyconfig.LoadConfig("", "")
				framework.ExpectNoError(err)
				sentinelContext := fmt.Sprintf("env-equals-sentinel-%d", time.Now().UnixNano())
				gomega.Expect(initialConfig.Contexts).NotTo(
					gomega.HaveKey(sentinelContext),
					"sentinel context must not preexist in the isolated home",
				)
				framework.ExpectNoError(dtc.f.DevsyContextCreate(ctx, sentinelContext))
				framework.ExpectNoError(dtc.f.DevsyContextUse(ctx, sentinelContext))

				priorConfig, err := devsyconfig.LoadConfig("", "")
				framework.ExpectNoError(err)
				priorContext := priorConfig.DefaultContext
				gomega.Expect(priorContext).To(gomega.Equal(sentinelContext))

				contextName := fmt.Sprintf("env-equals-%d", time.Now().UnixNano())
				gomega.Expect(priorConfig.Contexts).NotTo(
					gomega.HaveKey(contextName),
					"test context must not preexist in the isolated home",
				)
				framework.ExpectNoError(dtc.f.DevsyContextCreate(ctx, contextName))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					if err := dtc.f.DevsyContextUse(cleanupCtx, priorContext); err != nil {
						framework.ExpectNoError(err)
						return
					}
					if err := dtc.f.DevsyContextDelete(cleanupCtx, contextName); err != nil {
						framework.ExpectNoError(err)
						return
					}
					currentConfig, err := devsyconfig.LoadConfig("", "")
					framework.ExpectNoError(err)
					gomega.Expect(currentConfig.DefaultContext).To(gomega.Equal(priorContext))
				})
				framework.ExpectNoError(dtc.f.DevsyContextUse(ctx, contextName))
				framework.ExpectNoError(
					dtc.f.DevsyProviderAdd(ctx, dockerValue, "-o", "DOCKER_PATH=docker"),
				)

				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-workspace-env-equals", dtc.initialDir, dtc.f,
				)
				framework.ExpectNoError(err)

				framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir,
					"--workspace-env", "PLAIN=hello",
					"--workspace-env", "ONE_EQ=a=b",
					"--workspace-env", "TWO_EQ=a=b=c",
					"--workspace-env", "COMMA_EQ=x=1,y=2",
					"--workspace-env", "TRAILING_EQ=z=",
					"--workspace-env-file", filepath.Join(tempDir, "workspace.env"),
				))

				expected := "PLAIN=hello\nONE_EQ=a=b\nTWO_EQ=a=b=c\nCOMMA_EQ=x=1,y=2\n" +
					"TRAILING_EQ=z=\nFILE_ONE_EQ=k=v"
				expectedHook := expected + "\nREMOTE_EQ=remote=a=b"
				expectedSSH := expectedHook
				expectedEnvFile := expectedHook
				for _, phase := range []string{"postCreate", "postStart"} {
					out, err := readLifecycleFile(tempDir, phase+".env.out")
					framework.ExpectNoError(err)
					gomega.Expect(out).To(gomega.Equal(expectedHook), phase)
				}

				out, err := dtc.execSSHCapture(ctx, tempDir, `bash -l -c '
printf "PLAIN=%s\nONE_EQ=%s\nTWO_EQ=%s\nCOMMA_EQ=%s\nTRAILING_EQ=%s\nFILE_ONE_EQ=%s\nREMOTE_EQ=%s\n" \
  "$PLAIN" "$ONE_EQ" "$TWO_EQ" "$COMMA_EQ" "$TRAILING_EQ" "$FILE_ONE_EQ" "$REMOTE_EQ"'`)
				framework.ExpectNoError(err)
				gomega.Expect(out).To(gomega.Equal(expectedSSH), "SSH environment")

				// Filter in the container so unrelated persisted values never reach test logs.
				out, err = dtc.execSSHCapture(ctx, tempDir, `jq -r '.env |
"PLAIN=\(.PLAIN)\nONE_EQ=\(.ONE_EQ)\n" +
"TWO_EQ=\(.TWO_EQ)\nCOMMA_EQ=\(.COMMA_EQ)\n" +
"TRAILING_EQ=\(.TRAILING_EQ)\nFILE_ONE_EQ=\(.FILE_ONE_EQ)\n" +
"REMOTE_EQ=\(.REMOTE_EQ)"' /etc/envfile.json`)
				framework.ExpectNoError(err)
				gomega.Expect(out).To(gomega.Equal(expectedEnvFile), "persisted environment")

				// Remove the old output to prove postStartCommand runs again after restart.
				framework.ExpectNoError(os.Remove(filepath.Join(tempDir, "postStart.env.out")))
				framework.ExpectNoError(dtc.f.DevsyWorkspaceStop(ctx, tempDir))
				framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir))
				out, err = readLifecycleFile(tempDir, "postStart.env.out")
				framework.ExpectNoError(err)
				gomega.Expect(out).To(gomega.Equal(expectedHook), "postStart after restart")
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		ginkgo.It("mounts", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(
				ctx,
				"tests/up/testdata/docker-mounts",
				debugFlag,
			)
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			foo, err := dtc.execSSHCapture(ctx, workspace.ID, "cat $HOME/mnt1/foo.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(foo)).To(gomega.Equal("BAR"))

			bar, err := dtc.execSSHCapture(ctx, workspace.ID, "cat $HOME/mnt2/bar.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(bar)).To(gomega.Equal("FOO"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("custom image", func(ctx context.Context) {
			framework.SkipOnWindows("skipping on windows")

			tempDir, err := dtc.setupAndUp(
				ctx,
				"tests/up/testdata/docker",
				"--devcontainer-image",
				"ghcr.io/devsy-org/test-images/base:alpine",
			)
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "grep ^ID= /etc/os-release")
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, "ID=alpine\n")
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("custom image skip build", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(
				ctx,
				"tests/up/testdata/docker-with-multi-stage-build",
				"--devcontainer-image",
				"ghcr.io/devsy-org/test-images/base:alpine",
			)
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "grep ^ID= /etc/os-release")
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, "ID=alpine\n")
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("extra devcontainer merge", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-overlay-features",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			extraPath := path.Join(tempDir, "overlay", "extra.json")
			err = dtc.f.DevsyUp(
				ctx,
				tempDir,
				names.Flag(names.DevContainerOverlay),
				extraPath,
			)
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "bash -l -c 'echo -n $BASE_VAR'")
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, "base_value")

			out, err = dtc.f.DevsySSH(ctx, tempDir, "bash -l -c 'echo -n $EXTRA_VAR'")
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, "extra_value")

			for _, marker := range []string{"base-feature-installed", "overlay-feature-installed"} {
				_, err = dtc.f.DevsySSH(ctx, tempDir, "test -f /tmp/"+marker)
				framework.ExpectNoError(err)
			}

			err = dtc.f.DevsyWorkspaceDelete(ctx, tempDir)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It(
			"extra devcontainer features are installed for Dockerfile builds",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-extra-devcontainer-dockerfile",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)
				err = dtc.f.DevsyUp(ctx, tempDir,
					names.Flag(names.DevContainerOverlay),
					path.Join(tempDir, "overlay", "extra.json"),
				)
				framework.ExpectNoError(err)

				for _, marker := range []string{"base-feature-installed", "overlay-feature-installed"} {
					_, err = dtc.f.DevsySSH(ctx, tempDir, "test -f /tmp/"+marker)
					framework.ExpectNoError(err)
				}
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"structural overlay replaces the image with its Dockerfile and context",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-extra-devcontainer-structural",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)
				err = dtc.f.DevsyUp(ctx, tempDir,
					names.Flag(names.DevContainerOverlay),
					path.Join(tempDir, "overlay", "extra.json"),
				)
				framework.ExpectNoError(err)

				osRelease, err := dtc.f.DevsySSH(ctx, tempDir, "grep '^ID=' /etc/os-release")
				framework.ExpectNoError(err)
				framework.ExpectEqual(strings.TrimSpace(osRelease), "ID=ubuntu")
				generated, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/overlay-build-input.txt")
				framework.ExpectNoError(err)
				framework.ExpectEqual(strings.TrimSpace(generated), "generated-by-overlay-init")
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It("structural overlay replaces the primary image", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-extra-devcontainer-image-overlay",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)
			overlayPath := path.Join(tempDir, "overlay", "extra.json")
			err = dtc.f.DevsyUp(ctx, tempDir, names.Flag(names.DevContainerOverlay), overlayPath)
			framework.ExpectNoError(err)

			osRelease, err := dtc.f.DevsySSH(ctx, tempDir, "grep '^ID=' /etc/os-release")
			framework.ExpectNoError(err)
			framework.ExpectEqual(strings.TrimSpace(osRelease), "ID=alpine")

			//nolint:gosec // G304: fixture path is inside the test-owned temporary workspace.
			contents, err := os.ReadFile(overlayPath)
			framework.ExpectNoError(err)
			updatedImage := strings.Replace(string(contents), ":alpine", ":ubuntu", 1)
			gomega.Expect(updatedImage).NotTo(gomega.Equal(string(contents)))
			framework.ExpectNoError(os.WriteFile(overlayPath, []byte(updatedImage), 0o600))
			stdout, stderr, err := dtc.f.DevsyUpStreams(
				ctx, tempDir, names.Flag(names.DevContainerOverlay), overlayPath,
			)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stdout + "\n" + stderr).To(gomega.ContainSubstring("--recreate"))
			osRelease, err = dtc.f.DevsySSH(ctx, tempDir, "grep '^ID=' /etc/os-release")
			framework.ExpectNoError(err)
			framework.ExpectEqual(strings.TrimSpace(osRelease), "ID=alpine")

			err = dtc.f.DevsyUp(
				ctx,
				tempDir,
				"--recreate",
				names.Flag(names.DevContainerOverlay),
				overlayPath,
			)
			framework.ExpectNoError(err)
			osRelease, err = dtc.f.DevsySSH(ctx, tempDir, "grep '^ID=' /etc/os-release")
			framework.ExpectNoError(err)
			framework.ExpectEqual(strings.TrimSpace(osRelease), "ID=ubuntu")

			invalidBuild := `{"build":{"context":".","dockerfile":"overlay/missing.Dockerfile"}}`
			framework.ExpectNoError(os.WriteFile(overlayPath, []byte(invalidBuild), 0o600))
			err = dtc.f.DevsyUp(
				ctx,
				tempDir,
				"--recreate",
				names.Flag(names.DevContainerOverlay),
				overlayPath,
			)
			gomega.Expect(err).To(gomega.HaveOccurred())
			osRelease, err = dtc.f.DevsySSH(ctx, tempDir, "grep '^ID=' /etc/os-release")
			framework.ExpectNoError(err)
			framework.ExpectEqual(strings.TrimSpace(osRelease), "ID=ubuntu")
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("extra devcontainer override", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-extra-override",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			extraPath := path.Join(tempDir, "override.json")
			err = dtc.f.DevsyUp(
				ctx,
				tempDir,
				names.Flag(names.DevContainerOverlay),
				extraPath,
			)
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/test-var.out")
			framework.ExpectNoError(err)
			framework.ExpectEqual(strings.TrimSpace(out), "overridden_value")

			err = dtc.f.DevsyWorkspaceDelete(ctx, tempDir)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("postStartCommand runs after restart", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-post-start-restart",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			// First up: postStartCommand should run
			err = dtc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "cat $HOME/post-start-count.log")
			framework.ExpectNoError(err)
			lines := strings.Count(strings.TrimSpace(out), "\n") + 1
			gomega.Expect(lines).To(gomega.Equal(1),
				"postStartCommand should have run once after initial up")

			// Stop the workspace
			err = dtc.f.DevsyWorkspaceStop(ctx, tempDir)
			framework.ExpectNoError(err)

			// Second up (restart): postStartCommand should run again
			err = dtc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			out, err = dtc.f.DevsySSH(ctx, tempDir, "cat $HOME/post-start-count.log")
			framework.ExpectNoError(err)
			lines = strings.Count(strings.TrimSpace(out), "\n") + 1
			gomega.Expect(lines).To(gomega.Equal(2),
				"postStartCommand should have run again after restart")
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It("waitFor defers postCreateCommand to background", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-waitfor",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			err = dtc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			out, err := readLifecycleFile(tempDir, "on-create.out")
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.Equal("onCreateDone"))

			out, err = readLifecycleFile(tempDir, "update-content.out")
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.Equal("updateContentDone"))

			// Deferred hooks run in the background; verify completion and env substitution.
			gomega.Eventually(func() (string, error) {
				return readLifecycleFile(tempDir, "deferred.marker")
			}).WithTimeout(30*time.Second).WithPolling(2*time.Second).Should(
				gomega.Equal("postCreateDone"),
				"deferred postCreateCommand should eventually complete in background",
			)

			envPath, err := readLifecycleFile(tempDir, "deferred-env-path.out")
			framework.ExpectNoError(err)
			gomega.Expect(envPath).To(gomega.ContainSubstring("/usr/local/bin"),
				"deferred hook should receive resolved PATH, not ${containerEnv:PATH}")
			gomega.Expect(envPath).NotTo(gomega.ContainSubstring("${containerEnv:"),
				"deferred hook should not contain literal variable references")

			gomega.Eventually(func() (string, error) {
				return readLifecycleFile(tempDir, "post-start-deferred.out")
			}).WithTimeout(30*time.Second).WithPolling(2*time.Second).Should(
				gomega.Equal("postStartDone"),
				"deferred postStartCommand should eventually complete in background",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It(
			"skips the deferred post-create boundary and runs post-start",
			func(ctx context.Context) { dtc.verifySkippedDeferredPostCreate(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It("IDE accessible before postAttachCommand completes", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-post-attach-nonblocking",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			// devsy up with --ide none returns when IDE would open,
			// which should now be BEFORE postAttachCommand finishes
			err = dtc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			// postStartCommand should have completed (runs before result is sent)
			out, err := dtc.f.DevsySSH(ctx, tempDir, "cat $HOME/post-start.out")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("postStartDone"),
				"postStartCommand should have completed before devsy up returned")

			_, err = dtc.f.DevsySSH(ctx, tempDir, "cat $HOME/post-attach.out")
			gomega.Expect(err).To(gomega.HaveOccurred(),
				"postAttachCommand must still be blocked on the release marker")

			_, err = dtc.f.DevsySSH(ctx, tempDir, "touch $HOME/release-post-attach")
			framework.ExpectNoError(err)

			gomega.Eventually(func() string {
				out, err := dtc.f.DevsySSH(ctx, tempDir, "cat $HOME/post-attach.out 2>/dev/null")
				if err != nil {
					return ""
				}
				return strings.TrimSpace(out)
			}).WithTimeout(15*time.Second).WithPolling(500*time.Millisecond).Should(
				gomega.Equal("postAttachDone"),
				"postAttachCommand should complete promptly once released",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("postAttachCommand runs on every attach", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-post-attach-every-time",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			// First attach
			err = dtc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			gomega.Eventually(func() int {
				count, err := lifecycleMarkerCount(tempDir, ".devsy-post-attach.log")
				if err != nil {
					ginkgo.GinkgoWriter.Printf(
						"failed reading post-attach marker: %v\n",
						err,
					)
					return -1
				}
				return count
			}).WithTimeout(30*time.Second).WithPolling(250*time.Millisecond).Should(
				gomega.Equal(1),
				"postAttachCommand should run on first attach",
			)

			// Second attach (re-up the same workspace)
			err = dtc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			gomega.Eventually(func() int {
				count, err := lifecycleMarkerCount(tempDir, ".devsy-post-attach.log")
				if err != nil {
					ginkgo.GinkgoWriter.Printf(
						"failed reading post-attach marker: %v\n",
						err,
					)
					return -1
				}
				return count
			}).WithTimeout(30*time.Second).WithPolling(250*time.Millisecond).Should(
				gomega.Equal(2),
				"postAttachCommand should run again on second attach",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It(
			"initializeCommand with object syntax runs named sub-commands in parallel",
			func(ctx context.Context) {
				tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker-initcmd-parallel")
				framework.ExpectNoError(err)

				one, err := os.ReadFile( //nolint:gosec // G304
					filepath.Join(tempDir, "init-cmd-one.out"),
				)
				framework.ExpectNoError(err)
				gomega.Expect(string(one)).To(gomega.Equal("initCmdOne"))

				two, err := os.ReadFile( //nolint:gosec // G304
					filepath.Join(tempDir, "init-cmd-two.out"),
				)
				framework.ExpectNoError(err)
				gomega.Expect(string(two)).To(gomega.Equal("initCmdTwo"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"postCreateCommand with object syntax runs named sub-commands in parallel",
			func(ctx context.Context) {
				tempDir, err := dtc.setupAndUp(
					ctx,
					"tests/up/testdata/docker-postcreate-parallel",
				)
				framework.ExpectNoError(err)

				one, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/post-create-one.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(one)).To(gomega.Equal("postCreateOne"))

				two, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/post-create-two.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(two)).To(gomega.Equal("postCreateTwo"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It("security options", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker-securityopt")
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			var details []container.InspectResponse
			err = dtc.dockerHelper.Inspect(ctx, ids, "container", &details)
			framework.ExpectNoError(err)
			gomega.Expect(details[0].HostConfig.SecurityOpt).
				To(gomega.ContainElement("seccomp=unconfined"))
			gomega.Expect(details[0].HostConfig.SecurityOpt).
				To(gomega.ContainElement("apparmor=unconfined"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("custom workspace mount", func(ctx context.Context) {
			dtc.verifyCustomWorkspaceMount(ctx, "tests/up/testdata/docker-workspace-mount")
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It(
			"custom workspace mount with user-specified consistency",
			func(ctx context.Context) {
				dtc.verifyCustomWorkspaceMount(
					ctx,
					"tests/up/testdata/docker-workspace-mount-consistency",
				)
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It("CLI --mount flag creates additional mount", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(
				ctx,
				"tests/up/testdata/docker",
				"--mount", "type=volume,source=devsy-e2e-mount-test,target=/cli-mount-test",
			)
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			var details []container.InspectResponse
			err = dtc.dockerHelper.Inspect(ctx, ids, "container", &details)
			framework.ExpectNoError(err)

			hasCLIMount := false
			for _, m := range details[0].Mounts {
				if m.Destination == "/cli-mount-test" {
					hasCLIMount = true
					gomega.Expect(m.Type).To(gomega.Equal(mount.TypeVolume))
					break
				}
			}
			gomega.Expect(hasCLIMount).To(gomega.BeTrue())
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("secrets-file injects env into lifecycle commands", func(ctx context.Context) {
			framework.RegisterSecret("test-value-12345")
			framework.RegisterSecret("second-secret-42")
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-secrets-file",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			secretsDir, err := framework.CreateTempDir()
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(func() { _ = os.RemoveAll(secretsDir) })

			secretsFile := filepath.Join(secretsDir, "secrets.json")
			err = os.WriteFile(
				secretsFile,
				[]byte(`{"MY_SECRET":"test-value-12345","ANOTHER_SECRET":"second-secret-42"}`),
				0o600,
			)
			framework.ExpectNoError(err)

			err = dtc.f.DevsyUp(ctx, tempDir, "--secrets-file", secretsFile)
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/secret-check.out")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("test-value-12345"))

			out, err = dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/another-secret-check.out")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("second-secret-42"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It(
			"managed secret injects into lifecycle commands via --secret",
			func(ctx context.Context) {
				dtc.verifyManagedDelivery(ctx, managedDeliveryCase{
					fixture:    "tests/up/testdata/docker-managed-secret",
					store:      func(ctx context.Context) { dtc.storeSecret(ctx, "MANAGED_SECRET", "managed-value-99") },
					upArgs:     []string{"--secret", "MANAGED_SECRET"},
					sshCmd:     "cat /tmp/managed-secret-check.out",
					wantOutput: "managed-value-99",
				})
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"managed secret mounts as a file under /run/secrets via --secret type=mount",
			func(ctx context.Context) {
				dtc.verifyManagedDelivery(ctx, managedDeliveryCase{
					fixture: "tests/up/testdata/docker-managed-secret-mount",
					store:   func(ctx context.Context) { dtc.storeSecret(ctx, "MOUNTED_SECRET", "mounted-value-77") },
					upArgs: []string{
						"--secret",
						"MOUNTED_SECRET,type=mount,target=mounted_secret",
					},
					sshCmd:     "cat /tmp/mounted-secret-check.out",
					wantOutput: "mounted-value-77",
				})
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"adds a tmpfs before delivering a file secret to an existing workspace",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				contextName := fmt.Sprintf("late-file-secret-%d", time.Now().UnixNano())
				framework.ExpectNoError(dtc.f.DevsyContextCreate(ctx, contextName))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = dtc.f.DevsyContextUse(cleanupCtx, "default")
					_ = dtc.f.DevsyContextDelete(cleanupCtx, contextName)
				})
				framework.ExpectNoError(dtc.f.DevsyContextUse(ctx, contextName))
				framework.ExpectNoError(dtc.f.DevsyProviderAdd(
					ctx, dockerValue, "-o", "DOCKER_PATH=docker",
				))
				framework.ExpectNoError(dtc.f.DevsyProviderUse(ctx, dockerValue))

				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-managed-secret-runtime-mount",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(dtc.f.DevsyWorkspaceDelete, tempDir)
				framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir))

				uid, err := dtc.f.DevsySSH(ctx, tempDir, `printf %s "$DEVSY_WORKSPACE_UID"`)
				framework.ExpectNoError(err)
				workspace := &provider2.Workspace{UID: strings.TrimSpace(uid)}
				ids, err := dtc.findWorkspaceContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(ids).To(gomega.HaveLen(1))
				var beforeDetails []container.InspectResponse
				framework.ExpectNoError(
					dtc.dockerHelper.Inspect(ctx, ids, "container", &beforeDetails),
				)

				dtc.storeSecret(ctx, "LATE_FILE_SECRET", "sentinel-late-file-secret")
				framework.ExpectNoError(dtc.f.DevsyUp(
					ctx,
					tempDir,
					"--secret",
					"LATE_FILE_SECRET,type=mount,target=late_file_secret",
				))

				ids, err = dtc.findWorkspaceContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(ids).To(gomega.HaveLen(1))
				var afterDetails []container.InspectResponse
				framework.ExpectNoError(
					dtc.dockerHelper.Inspect(ctx, ids, "container", &afterDetails),
				)
				gomega.Expect(afterDetails[0].ID).NotTo(gomega.Equal(beforeDetails[0].ID))
				gomega.Expect(afterDetails[0].Mounts).To(gomega.ContainElement(gomega.Satisfy(
					func(mount container.MountPoint) bool {
						return mount.Destination == "/run/secrets" && mount.Type == "tmpfs"
					},
				)))

				out, err := dtc.f.DevsySSH(ctx, tempDir,
					`if [ "$(cat /run/secrets/late_file_secret)" = sentinel-late-file-secret ]; `+
						`then printf present; else printf absent; fi`)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("present"))
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"managed env var injects into the workspace via --env",
			func(ctx context.Context) {
				dtc.verifyManagedDelivery(ctx, managedDeliveryCase{
					fixture:    "tests/up/testdata/docker-managed-secret",
					store:      func(ctx context.Context) { dtc.storeEnv(ctx, "MANAGED_ENV", "env-value-55") },
					upArgs:     []string{"--env", "MANAGED_ENV"},
					sshCmd:     "bash -l -c 'echo -n $MANAGED_ENV'",
					wantOutput: "env-value-55",
				})
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"context-attached managed env var injects without --env and is removed after detach",
			func(ctx context.Context) {
				dtc.verifyContextAttachment(ctx, contextAttachmentCase{
					contextPrefix: "managed-env",
					testdataDir:   "tests/up/testdata/docker-managed-env-attached",
					store:         dtc.storeEnv,
					command:       envCmd,
					name:          "ATTACHED_ENV",
					checkFile:     "/tmp/attached-env-check.out",
				})
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"workspace environment overrides a context-attached managed environment value",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				contextName := fmt.Sprintf("managed-env-override-%d", time.Now().UnixNano())
				framework.ExpectNoError(dtc.f.DevsyContextCreate(ctx, contextName))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = dtc.f.DevsyContextUse(cleanupCtx, "default")
					_ = dtc.f.DevsyContextDelete(cleanupCtx, contextName)
				})
				framework.ExpectNoError(dtc.f.DevsyContextUse(ctx, contextName))
				framework.ExpectNoError(
					dtc.f.DevsyProviderAdd(ctx, dockerValue, "-o", "DOCKER_PATH=docker"),
				)
				framework.ExpectNoError(dtc.f.DevsyProviderUse(ctx, dockerValue))

				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-managed-env-attached",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)
				dtc.storeEnv(ctx, "ATTACHED_ENV", "stored-value")
				_, err = dtc.f.ExecCommandOutput(ctx, []string{envCmd, attach, "ATTACHED_ENV"})
				framework.ExpectNoError(err)

				framework.ExpectNoError(dtc.f.DevsyUp(
					ctx, tempDir, "--workspace-env", "ATTACHED_ENV=custom-value",
				))
				out, err := dtc.f.DevsySSH(ctx, tempDir, `bash -l -c 'printf %s "$ATTACHED_ENV"'`)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("custom-value"))

				framework.ExpectNoError(dtc.f.DevsyUpRecreate(
					ctx,
					tempDir,
					"--workspace-env",
					"ATTACHED_ENV=custom-value",
				))
				out, err = dtc.f.DevsySSH(ctx, tempDir, `bash -l -c 'printf %s "$ATTACHED_ENV"'`)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("custom-value"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"context-attached managed secret injects without --secret and is removed after detach",
			func(ctx context.Context) {
				dtc.verifyContextAttachment(ctx, contextAttachmentCase{
					contextPrefix: "managed-secret",
					testdataDir:   "tests/up/testdata/docker-managed-secret-attached",
					store:         dtc.storeSecret,
					command:       secretCmd,
					name:          attachedSecret,
					checkFile:     "/tmp/attached-secret-check.out",
					sessionCheck:  `if [ "$ATTACHED_SECRET" = expected-value ]; then printf present; else printf absent; fi`,
					sessionFile:   attachedSecret,
				})
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"migrates an existing workspace when a terminal secret is attached later",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				contextName := fmt.Sprintf("late-secret-%d", time.Now().UnixNano())
				framework.ExpectNoError(dtc.f.DevsyContextCreate(ctx, contextName))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = dtc.f.DevsyContextUse(cleanupCtx, "default")
					_ = dtc.f.DevsyContextDelete(cleanupCtx, contextName)
				})
				framework.ExpectNoError(dtc.f.DevsyContextUse(ctx, contextName))
				framework.ExpectNoError(dtc.f.DevsyProviderAdd(
					ctx, dockerValue, "-o", "DOCKER_PATH=docker",
				))
				framework.ExpectNoError(dtc.f.DevsyProviderUse(ctx, dockerValue))

				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-managed-secret-collision", dtc.initialDir, dtc.f,
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(dtc.f.DevsyWorkspaceDelete, tempDir)
				framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir))

				uid, err := dtc.f.DevsySSH(ctx, tempDir, `printf %s "$DEVSY_WORKSPACE_UID"`)
				framework.ExpectNoError(err)
				workspace := &provider2.Workspace{UID: strings.TrimSpace(uid)}
				ids, err := dtc.findWorkspaceContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(ids).To(gomega.HaveLen(1))
				var beforeDetails []container.InspectResponse
				framework.ExpectNoError(
					dtc.dockerHelper.Inspect(ctx, ids, "container", &beforeDetails),
				)

				dtc.storeSecret(ctx, attachedSecret, "sentinel-late-secret")
				_, err = dtc.f.ExecCommandOutput(
					ctx,
					[]string{secretCmd, attach, attachedSecret},
				)
				framework.ExpectNoError(err)
				secretList, _, err := dtc.f.ExecCommandCapture(ctx,
					[]string{secretCmd, "list", "--result-format", "json"})
				framework.ExpectNoError(err)
				gomega.Expect(secretList).To(gomega.ContainSubstring(`"name": "ATTACHED_SECRET"`))
				gomega.Expect(secretList).To(gomega.ContainSubstring(`"attached": true`))
				framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir))

				ids, err = dtc.findWorkspaceContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(ids).To(gomega.HaveLen(1))
				var afterDetails []container.InspectResponse
				framework.ExpectNoError(
					dtc.dockerHelper.Inspect(ctx, ids, "container", &afterDetails),
				)
				gomega.Expect(afterDetails[0].ID).NotTo(gomega.Equal(beforeDetails[0].ID))
				gomega.Expect(afterDetails[0].Mounts).To(gomega.ContainElement(gomega.Satisfy(
					func(mount container.MountPoint) bool {
						return mount.Destination == "/run/devsy/secrets-env" &&
							mount.Type == "tmpfs"
					},
				)))

				out, err := dtc.f.DevsySSH(ctx, tempDir,
					`if [ -f /run/devsy/secrets-env/ATTACHED_SECRET ]; then `+
						`if [ "$(cat /run/devsy/secrets-env/ATTACHED_SECRET)" = `+
						`sentinel-late-secret ]; then printf file-attached; else printf file-other; fi; `+
						`else printf file-absent; fi`)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("file-attached"))
				out, err = dtc.f.DevsySSH(
					ctx,
					tempDir,
					`case "$ATTACHED_SECRET" in `+
						`sentinel-late-secret) printf attached;; base-value) printf base;; `+
						`'') printf absent;; *) printf other;; esac`,
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("attached"))
				mode, err := dtc.f.DevsySSH(
					ctx,
					tempDir,
					"stat -c %a /run/devsy/secrets-env/ATTACHED_SECRET",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(mode)).To(gomega.Equal("600"))
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"explicit lifecycle secret and secrets file do not reach terminal sessions",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-managed-secret-attached", dtc.initialDir, dtc.f,
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(dtc.f.DevsyWorkspaceDelete, tempDir)

				dtc.storeSecret(ctx, "SESSION_SCOPE_SECRET", "sentinel-explicit-secret")
				framework.RegisterSecret("sentinel-file-secret")
				secretsFile := filepath.Join(tempDir, "session-scope.secrets.json")
				framework.ExpectNoError(os.WriteFile(
					secretsFile, []byte(`{"SESSION_FILE_SECRET":"sentinel-file-secret"}`), 0o600,
				))

				framework.ExpectNoError(dtc.f.DevsyUp(
					ctx, tempDir, "--secret", "SESSION_SCOPE_SECRET",
				))
				checkExplicitAbsent := `if [ -z "$SESSION_SCOPE_SECRET" ]; then printf absent; else printf present; fi`
				out, err := dtc.f.DevsySSH(ctx, tempDir, checkExplicitAbsent)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("absent"))

				framework.ExpectNoError(dtc.f.DevsyUpRecreate(
					ctx, tempDir, "--secrets-file", secretsFile,
				))
				checkFileAbsent := `if [ -z "$SESSION_FILE_SECRET" ]; then printf absent; else printf present; fi`
				out, err = dtc.f.DevsySSH(ctx, tempDir, checkFileAbsent)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("absent"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It("multi devcontainer selection", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-multi-devcontainer",
				dtc.initialDir,
				dtc.f,
			)
			framework.ExpectNoError(err)

			err = dtc.f.DevsyUp(ctx, tempDir, names.Flag(names.DevContainer), "id:python")
			framework.ExpectNoError(err)

			out, err := dtc.f.DevsySSH(ctx, tempDir, "bash -l -c 'echo -n $DEVCONTAINER_TYPE'")
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, "python")

			err = dtc.f.DevsyWorkspaceDelete(ctx, tempDir)
			framework.ExpectNoError(err)

			err = dtc.f.DevsyUp(ctx, tempDir, names.Flag(names.DevContainer), "id:go")
			framework.ExpectNoError(err)

			out, err = dtc.f.DevsySSH(ctx, tempDir, "bash -l -c 'echo -n $DEVCONTAINER_TYPE'")
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, "go")

			err = dtc.f.DevsyWorkspaceDelete(ctx, tempDir)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("overrideCommand false preserves image entrypoint", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker-override-command-false")
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			var details []container.InspectResponse
			err = dtc.dockerHelper.Inspect(ctx, ids, "container", &details)
			framework.ExpectNoError(err)

			gomega.Expect(details[0].Config.Cmd).To(gomega.ContainElement("sleep"),
				"image cmd should be preserved when overrideCommand is false")
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It("overrideCommand default overrides image entrypoint", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker")
			framework.ExpectNoError(err)

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := dtc.findWorkspaceContainer(ctx, workspace)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			var details []container.InspectResponse
			err = dtc.dockerHelper.Inspect(ctx, ids, "container", &details)
			framework.ExpectNoError(err)

			gomega.Expect(details[0].Config.Cmd).To(gomega.HaveLen(3),
				"image cmd should be overridden by default")
			gomega.Expect(details[0].Config.Cmd[0]).To(gomega.Equal("-c"))
			gomega.Expect(details[0].Config.Cmd[2]).To(gomega.Equal("-"))
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It("id-label replaces default container label", func(ctx context.Context) {
			tempDir, err := dtc.setupAndUp(ctx, "tests/up/testdata/docker",
				"--id-label", "devsy.test.app=myproject",
				"--id-label", "devsy.test.env=ci")
			framework.ExpectNoError(err)

			ids, err := dtc.dockerHelper.FindContainer(
				ctx,
				[]string{"devsy.test.app=myproject", "devsy.test.env=ci"},
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1))

			var containerDetails []container.InspectResponse
			err = dtc.dockerHelper.Inspect(ctx, ids, "container", &containerDetails)
			framework.ExpectNoError(err)
			gomega.Expect(containerDetails[0].Config.Labels).To(gomega.HaveKeyWithValue(
				"devsy.test.app", "myproject"))
			gomega.Expect(containerDetails[0].Config.Labels).To(gomega.HaveKeyWithValue(
				"devsy.test.env", "ci"))

			workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)
			gomega.Expect(containerDetails[0].Config.Labels["dev.containers.id"]).
				NotTo(gomega.Equal(workspace.UID),
					"workspace UID should not be used as label when --id-label is specified")
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It(
			"reads the linked Git worktree through an explicit common directory mount",
			ginkgo.Label(envEqualsIsolatedHomeLabel),
			func(ctx context.Context) {
				if runtime.GOOS != osLinux {
					ginkgo.Skip("requires local Linux Docker")
				}
				checkLinkedWorktree(ctx, dtc.f)
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		ginkgo.It(
			"commits in a linked Git worktree without opening the main repository to attack",
			ginkgo.Label(envEqualsIsolatedHomeLabel),
			func(ctx context.Context) {
				if runtime.GOOS != osLinux {
					ginkgo.Skip("requires local Linux Docker")
				}
				checkAutomaticWorktree(ctx, dtc.f)
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		ginkgo.It(
			"deletes branches in a linked Git worktree with full access",
			ginkgo.Label(envEqualsIsolatedHomeLabel),
			func(ctx context.Context) {
				if runtime.GOOS != osLinux {
					ginkgo.Skip("requires local Linux Docker")
				}
				checkFullAccessWorktree(ctx, dtc.f)
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		ginkgo.It(
			"gives a branch its own worktree and removes it once merged and clean",
			ginkgo.Label(envEqualsIsolatedHomeLabel),
			func(ctx context.Context) {
				if runtime.GOOS != osLinux {
					ginkgo.Skip("requires local Linux Docker")
				}
				checkBranchWorktree(ctx, dtc.f)
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		ginkgo.It(
			"git safe.directory configured for non-root bind-mounted workspace",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-nonroot-user",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)

				//nolint:gosec // G204: tempDir is an isolated test directory
				cmd := exec.Command("git", "init", tempDir)
				out, err := cmd.CombinedOutput()
				framework.ExpectNoError(err, "git init failed: %s", string(out))

				err = dtc.f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)

				whoami, err := dtc.execSSHCapture(ctx, workspace.ID, "whoami")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(whoami)).To(gomega.Equal("devsyuser"))
				safeDirs, err := dtc.execSSHCapture(
					ctx,
					workspace.ID,
					"git config --system --get-all safe.directory",
				)
				framework.ExpectNoError(err)

				pwd, err := dtc.execSSHCapture(ctx, workspace.ID, "pwd")
				framework.ExpectNoError(err)
				cleanPWD := strings.TrimSpace(pwd)

				lines := strings.Split(strings.TrimSpace(safeDirs), "\n")
				gomega.Expect(lines).To(gomega.ContainElement(cleanPWD),
					"exact workspace path must be in safe.directory")
				for _, line := range lines {
					gomega.Expect(line).NotTo(gomega.Equal("*"),
						"safe.directory must not contain a wildcard entry")
					gomega.Expect(line).NotTo(gomega.HavePrefix("/workspaces/*"),
						"safe.directory must not contain a wildcard path")
				}

				status, err := dtc.execSSHCapture(ctx, workspace.ID, "git status --porcelain")
				framework.ExpectNoError(err, "git status failed: %s", status)

				loopCmd := "for i in $(seq 1 100); do git status --porcelain >/dev/null || exit 1; done"
				_, err = dtc.execSSHCapture(ctx, workspace.ID, loopCmd)
				framework.ExpectNoError(err, "repeated git status failed")
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)
	},
)

func (dtc *dockerTestContext) verifySkippedDeferredPostCreate(ctx context.Context) {
	tempDir, err := setupWorkspace("tests/up/testdata/docker", dtc.initialDir, dtc.f)
	framework.ExpectNoError(err)
	root, err := os.OpenRoot(tempDir)
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(root.Close)
	framework.ExpectNoError(root.WriteFile(".devcontainer.json", []byte(`{
		"image": "ghcr.io/devsy-org/test-images/go:1",
		"waitFor": "postCreateCommand",
		"postCreateCommand": {"fails": "exit 7", "writes": "echo unexpected > skipped.out"},
		"postStartCommand": "echo ready >> started.out"
	}`), 0o600))

	framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir, names.Flag(names.SkipPostCreate)))
	gomega.Eventually(ctx, func() (string, error) {
		return readLifecycleFile(tempDir, "started.out")
	}).WithTimeout(30 * time.Second).Should(gomega.Equal("ready"))
	_, err = root.Stat("skipped.out")
	gomega.Expect(err).To(gomega.MatchError(os.ErrNotExist))
}

type managedDeliveryCase struct {
	fixture    string
	store      func(context.Context)
	upArgs     []string
	sshCmd     string
	wantOutput string
}

func (dtc *dockerTestContext) verifyCustomWorkspaceMount(ctx context.Context, fixture string) {
	tempDir, err := dtc.setupAndUp(ctx, fixture)
	framework.ExpectNoError(err)

	workspace, err := dtc.f.FindWorkspace(ctx, tempDir)
	framework.ExpectNoError(err)

	ids, err := dtc.findWorkspaceContainer(ctx, workspace)
	framework.ExpectNoError(err)
	gomega.Expect(ids).To(gomega.HaveLen(1))

	var details []container.InspectResponse
	err = dtc.dockerHelper.Inspect(ctx, ids, "container", &details)
	framework.ExpectNoError(err)

	hasCustomMount := false
	for _, m := range details[0].Mounts {
		if m.Destination == "/custom-workspace" {
			hasCustomMount = true
			break
		}
	}
	gomega.Expect(hasCustomMount).To(gomega.BeTrue())
}

func (dtc *dockerTestContext) verifyManagedDelivery(
	ctx context.Context,
	tc managedDeliveryCase,
) {
	framework.UseFileSecretsBackend()

	tempDir, err := setupWorkspace(tc.fixture, dtc.initialDir, dtc.f)
	framework.ExpectNoError(err)

	tc.store(ctx)

	err = dtc.f.DevsyUp(ctx, append([]string{tempDir}, tc.upArgs...)...)
	framework.ExpectNoError(err)

	out, err := dtc.f.DevsySSH(ctx, tempDir, tc.sshCmd)
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(tc.wantOutput))
}
