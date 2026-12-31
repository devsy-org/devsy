package configapply

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	expansionPath      = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	expansionRemoteEnv = "remoteEnv"
	expansionEmpty     = "EMPTY"
)

var _ = ginkgo.Describe(
	"manual lifecycle container environment expansion",
	ginkgo.Label("config-apply"),
	func() {
		ginkgo.DescribeTable(
			"resolves remote environment without changing the container",
			func(ctx context.Context, replay bool) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				containerID := startExpansionContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)
				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				ginkgo.GinkgoT().Setenv("HIDDEN_SETTING", "host")
				writeDevcontainerJSON(tmpDir, map[string]any{
					imageKey: alpineImage,
					expansionRemoteEnv: map[string]any{
						"HIDDEN_SETTING": nil,
						"PATH":           "/opt/tools/bin:${containerEnv:PATH}",
						expansionEmpty:   "${containerEnv:EMPTY:fallback}",
						"DEFAULT":        "${containerEnv:DEVSY_EXPANSION_MISSING:fallback}",
						"MISSING":        "${containerEnv:DEVSY_EXPANSION_MISSING}",
						"EQUALS":         "${containerEnv:EQUALS}",
						"NESTED":         "${containerEnv:NESTED}",
						"UNCHANGED":      "plain-value",
					},
					postCreateCommandKey: []string{
						"sh", "-c",
						`printf "%s|%s|%s|%s|%s|%s|%s|%s" "$PATH" "$EMPTY" "$DEFAULT" "$MISSING" ` +
							`"$EQUALS" "$NESTED" "$UNCHANGED" "${HIDDEN_SETTING-unset}" > /tmp/expansion-result`,
					},
				})

				args := []string{
					configGroup, applyCommand, containerFlag, containerID,
					configFlag, filepath.Join(tmpDir, ".devcontainer", devcontainerFn),
				}
				if replay {
					args = []string{
						"internal",
						"run-user-commands",
						"--container-id",
						containerID,
						"--workspace-folder",
						tmpDir,
						configFlag,
						filepath.Join(".devcontainer", devcontainerFn),
					}
				}
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, args)
				framework.ExpectNoError(err)

				gomega.Expect(dockerExecInContainer(ctx, containerID, "cat", "/tmp/expansion-result")).
					To(gomega.Equal(
						"/opt/tools/bin:" + expansionPath +
							"||fallback||left=middle=right|${containerEnv:EQUALS}|plain-value|unset",
					),
					)
				gomega.Expect(dockerExecInContainer(ctx, containerID, "sh", "-c", `printf "%s|%s|%s" "$PATH" "$EMPTY" "$EQUALS"`)).
					To(gomega.Equal(expansionPath + "||left=middle=right"))
			},
			ginkgo.Entry(
				"config apply expands container environment",
				false,
				ginkgo.SpecTimeout(framework.TimeoutShort()),
			),
			ginkgo.Entry("explicit container replay expands container environment", true,
				ginkgo.SpecTimeout(framework.TimeoutShort())),
		)

		ginkgo.It(
			"explicit container replay resolves file overrides before literal CLI assignments",
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				containerID := startExpansionContainer(ctx)
				ginkgo.DeferCleanup(removeContainer, containerID)
				tmpDir, err := framework.CreateTempDir()
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, initialDir, tmpDir)

				writeDevcontainerJSON(tmpDir, map[string]any{
					imageKey:             alpineImage,
					expansionRemoteEnv:   map[string]string{"FILE_VALUE": "base", "CHOICE": "base"},
					postCreateCommandKey: `sh -c 'printf "%s|%s" "$FILE_VALUE" "$CHOICE" > /tmp/override-result'`,
				})
				override, err := json.Marshal(map[string]any{
					expansionRemoteEnv: map[string]string{
						"FILE_VALUE": "file:${containerEnv:EQUALS}",
						"CHOICE":     "file:${containerEnv:EQUALS}",
					},
				})
				framework.ExpectNoError(err)
				overridePath := filepath.Join(tmpDir, "override.json")
				framework.ExpectNoError(os.WriteFile(overridePath, override, 0o600))
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_, _, err = f.ExecCommandCapture(ctx, []string{
					"internal",
					"run-user-commands",
					"--container-id",
					containerID,
					"--workspace-folder",
					tmpDir,
					configFlag,
					filepath.Join(".devcontainer", devcontainerFn),
					"--override-config",
					overridePath,
					"--remote-env",
					"CHOICE=${containerEnv:EQUALS}",
				})
				framework.ExpectNoError(err)
				gomega.Expect(dockerExecInContainer(ctx, containerID, "cat", "/tmp/override-result")).
					To(gomega.Equal("file:left=middle=right|${containerEnv:EQUALS}"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	},
)

func startExpansionContainer(ctx context.Context) string {
	cmd := exec.CommandContext(
		ctx,
		dockerBin,
		"run",
		"-d",
		"-e",
		"PATH="+expansionPath,
		"-e",
		"EMPTY=",
		"-e",
		"EQUALS=left=middle=right",
		"-e",
		"NESTED=${containerEnv:EQUALS}",
		"-e",
		"HIDDEN_SETTING=image",
		alpineImage,
		"sleep",
		"3600",
	)
	output, err := cmd.Output()
	framework.ExpectNoError(err)
	return strings.TrimSpace(string(output))
}
