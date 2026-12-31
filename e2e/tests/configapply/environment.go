package configapply

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe(
	"config apply environment precedence",
	ginkgo.Label("config-apply"),
	func() {
		ginkgo.It(
			"prefers remote values in hooks without changing the container environment",
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)

				cmd := exec.CommandContext(
					ctx, dockerBin, "run", "-d", "-e", "MODE=original", "-e", "EMPTY=original",
					"-e", "NULL_VALUE=original", alpineImage, "sleep", "3600",
				)
				output, err := cmd.Output()
				framework.ExpectNoError(err)
				containerID := strings.TrimSpace(string(output))
				ginkgo.DeferCleanup(removeContainer, containerID)

				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				writeDevcontainerJSON(tmpDir, map[string]any{
					imageKey: alpineImage,
					"containerEnv": map[string]string{
						"MODE":           "container",
						"EMPTY":          "container",
						"CONTAINER_ONLY": "container-only",
						"NULL_VALUE":     "container-null",
					},
					"remoteEnv": map[string]any{
						"MODE":        "remote",
						"EMPTY":       "",
						"REMOTE_ONLY": "remote-only",
						"NULL_VALUE":  nil,
					},
					postCreateCommandKey: `sh -c 'printf "%s|%s|%s|%s|%s|%s" ` +
						`"$MODE" "${EMPTY+x}" "$EMPTY" "$CONTAINER_ONLY" "$REMOTE_ONLY" ` +
						`"${NULL_VALUE-unset}" > /tmp/apply-environment'`,
				})

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					configGroup, applyCommand, containerFlag, containerID,
					configFlag, filepath.Join(tmpDir, ".devcontainer", devcontainerFn),
				})
				framework.ExpectNoError(err)

				gomega.Expect(dockerExecInContainer(ctx, containerID, "cat", "/tmp/apply-environment")).
					To(
						gomega.Equal("remote|x||container-only|remote-only|unset"),
					)
				original := dockerExecInContainer(ctx, containerID, "sh", "-c",
					`printf "%s|%s|%s" "$MODE" "$EMPTY" "$NULL_VALUE"`)
				gomega.Expect(original).To(gomega.Equal("original|original|original"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	},
)
