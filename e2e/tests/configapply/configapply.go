package configapply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	configGroup    = "config"
	applyCommand   = "apply"
	containerFlag  = "--container"
	configFlag     = "--config"
	alpineImage    = "alpine"
	dockerBin      = "docker"
	imageKey       = "image"
	devcontainerFn = "devcontainer.json"

	postCreateCommandKey = "postCreateCommand"
)

var _ = ginkgo.Describe(
	"devsy config apply command",
	ginkgo.Label("config-apply"),
	ginkgo.Ordered,
	func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
		})

		lifecycleHookTimeout := ginkgo.SpecTimeout(framework.TimeoutShort())

		ginkgo.It("replays an absolute config against a running container",
			ginkgo.Label("run-user-commands"), func(ctx context.Context) {
				containerID := startAlpineContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)
				dir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, dir)
				writeDevcontainerJSON(dir, map[string]any{
					postCreateCommandKey: "printf selected > /tmp/replay-result",
				})

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					"internal", "run-user-commands", "--container-id", containerID,
					configFlag, filepath.Join(dir, ".devcontainer", devcontainerFn),
				})
				framework.ExpectNoError(err)
				out := dockerExecInContainer(ctx, containerID, "cat", "/tmp/replay-result")
				gomega.Expect(out).To(gomega.Equal("selected"))
			}, lifecycleHookTimeout)

		// Empty table text keeps spec names identical to the standalone Its this replaces.
		ginkgo.DescribeTable(
			"",
			func(ctx context.Context, hookKey, markerPath string) {
				containerID := startAlpineContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)

				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				devcontainerJSON := map[string]any{
					imageKey: alpineImage,
					hookKey:  "touch " + markerPath,
				}
				writeDevcontainerJSON(tmpDir, devcontainerJSON)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					configGroup, applyCommand,
					containerFlag, containerID,
					configFlag, filepath.Join(tmpDir, ".devcontainer", devcontainerFn),
				})
				framework.ExpectNoError(err)

				out := dockerExecInContainer(ctx, containerID, "cat", markerPath)
				gomega.Expect(out).To(gomega.BeEmpty())
			},
			ginkgo.EntryDescription("should execute %[1]s in a running container"),
			ginkgo.Entry(nil, postCreateCommandKey, "/tmp/setup-test-marker", lifecycleHookTimeout),
			ginkgo.Entry(nil, "postStartCommand", "/tmp/poststart-marker", lifecycleHookTimeout),
			ginkgo.Entry(nil, "onCreateCommand", "/tmp/oncreate-marker", lifecycleHookTimeout),
			ginkgo.Entry(
				nil,
				"updateContentCommand",
				"/tmp/updatecontent-marker",
				lifecycleHookTimeout,
			),
			ginkgo.Entry(nil, "postAttachCommand", "/tmp/postattach-marker", lifecycleHookTimeout),
		)

		ginkgo.DescribeTable(
			"",
			func(ctx context.Context, envKey, envName, envValue, markerPath string) {
				containerID := startAlpineContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)

				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				devcontainerJSON := map[string]any{
					imageKey: alpineImage,
					envKey:   map[string]string{envName: envValue},
					postCreateCommandKey: fmt.Sprintf(
						"sh -c 'echo -n $%s > %s'",
						envName,
						markerPath,
					),
				}
				writeDevcontainerJSON(tmpDir, devcontainerJSON)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					configGroup, applyCommand,
					containerFlag, containerID,
					configFlag, filepath.Join(tmpDir, ".devcontainer", devcontainerFn),
				})
				framework.ExpectNoError(err)

				out := dockerExecInContainer(ctx, containerID, "cat", markerPath)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(envValue))
			},
			ginkgo.EntryDescription("should pass %[1]s to lifecycle commands"),
			ginkgo.Entry(
				nil,
				"containerEnv",
				"MY_VAR",
				"hello_world",
				"/tmp/env-marker",
				lifecycleHookTimeout,
			),
			ginkgo.Entry(
				nil,
				"remoteEnv",
				"REMOTE_VAR",
				"remote_env_works",
				"/tmp/remoteenv-marker",
				lifecycleHookTimeout,
			),
		)

		ginkgo.It("reports named failures by key regardless of which command finishes first",
			func(ctx context.Context) {
				containerID := startAlpineContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)
				dir := ginkgo.GinkgoT().TempDir()
				f := framework.NewDefaultFramework(filepath.Join(initialDir, "bin"))
				for _, delayed := range []string{"a", "b"} {
					hook := map[string]string{"a": "exit 3", "b": "exit 7"}
					hook[delayed] = "sleep 0.5; " + hook[delayed]
					writeDevcontainerJSON(dir, map[string]any{
						imageKey: alpineImage, postCreateCommandKey: hook,
					})
					_, stderr, err := f.ExecCommandCapture(ctx, []string{
						configGroup, applyCommand, containerFlag, containerID,
						configFlag, filepath.Join(dir, ".devcontainer", devcontainerFn),
						"--log-format", "plain", "--result-format", "text",
					})
					exit, ok := errors.AsType[*exec.ExitError](err)
					gomega.Expect(ok).To(gomega.BeTrue(), stderr)
					gomega.Expect(exit.ExitCode()).To(gomega.Equal(3), stderr)
				}
			}, lifecycleHookTimeout)

		ginkgo.It("should execute all lifecycle hooks in spec order",
			func(ctx context.Context) {
				containerID := startAlpineContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)

				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				devcontainerJSON := map[string]any{
					imageKey:               alpineImage,
					"onCreateCommand":      "sh -c 'echo -n 1 >> /tmp/order-marker'",
					"updateContentCommand": "sh -c 'echo -n 2 >> /tmp/order-marker'",
					postCreateCommandKey:   "sh -c 'echo -n 3 >> /tmp/order-marker'",
					"postStartCommand":     "sh -c 'echo -n 4 >> /tmp/order-marker'",
					"postAttachCommand":    "sh -c 'echo -n 5 >> /tmp/order-marker'",
				}
				writeDevcontainerJSON(tmpDir, devcontainerJSON)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					configGroup, applyCommand,
					containerFlag, containerID,
					configFlag, filepath.Join(tmpDir, ".devcontainer", devcontainerFn),
				})
				framework.ExpectNoError(err)

				out := dockerExecInContainer(ctx, containerID, "cat", "/tmp/order-marker")
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("12345"))
			}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("should install a feature into the container",
			func(ctx context.Context) {
				containerID := startAlpineContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)

				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				localFeatureDir := filepath.Join(tmpDir, ".devcontainer", "my-feature")
				// #nosec G301 -- test helper creating feature directory structure
				err = os.MkdirAll(localFeatureDir, 0o750)
				framework.ExpectNoError(err)

				featureJSON := map[string]any{
					"id":      "my-feature",
					"version": "1.0.0",
					"name":    "My Test Feature",
				}
				featureData, err := json.Marshal(featureJSON)
				framework.ExpectNoError(err)
				err = os.WriteFile(
					filepath.Join(localFeatureDir, "devcontainer-feature.json"),
					featureData, 0o600,
				)
				framework.ExpectNoError(err)

				installScript := "#!/bin/sh\ntouch /tmp/feature-installed-marker\n"
				// #nosec G306 -- install script must be executable for feature installation
				err = os.WriteFile(
					filepath.Join(localFeatureDir, "install.sh"),
					[]byte(installScript), 0o600,
				)
				framework.ExpectNoError(err)

				devcontainerJSON := map[string]any{
					imageKey: alpineImage,
					"features": map[string]any{
						"./my-feature": map[string]any{},
					},
				}
				writeDevcontainerJSON(tmpDir, devcontainerJSON)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					configGroup, applyCommand,
					containerFlag, containerID,
					configFlag, filepath.Join(tmpDir, ".devcontainer", devcontainerFn),
				})
				framework.ExpectNoError(err)

				out := dockerExecInContainer(
					ctx,
					containerID,
					"cat",
					"/tmp/feature-installed-marker",
				)
				gomega.Expect(out).To(gomega.BeEmpty())
			}, ginkgo.SpecTimeout(framework.TimeoutShort()))
	},
)

func startAlpineContainer(ctx context.Context) string {
	cmd := exec.CommandContext(
		ctx, dockerBin, "run", "-d", alpineImage, "sleep", "3600",
	)
	out, err := cmd.Output()
	framework.ExpectNoError(err)
	return strings.TrimSpace(string(out))
}

func removeContainer(containerID string) {
	// #nosec G204 -- test helper with controlled input
	cmd := exec.Command(dockerBin, "rm", "-f", containerID)
	_ = cmd.Run()
}

func dockerExecInContainer(
	ctx context.Context,
	containerID string,
	args ...string,
) string {
	execArgs := append([]string{"exec", containerID}, args...)
	// #nosec G204 -- test helper with controlled input
	cmd := exec.CommandContext(ctx, dockerBin, execArgs...)
	out, err := cmd.CombinedOutput()
	framework.ExpectNoError(err)
	return string(out)
}

func writeDevcontainerJSON(dir string, cfg map[string]any) {
	devcontainerDir := filepath.Join(dir, ".devcontainer")
	err := os.MkdirAll(devcontainerDir, 0o700)
	framework.ExpectNoError(err)

	data, err := json.Marshal(cfg)
	framework.ExpectNoError(err)

	err = os.WriteFile(
		filepath.Join(devcontainerDir, devcontainerFn), data, 0o600,
	)
	framework.ExpectNoError(err)
}
