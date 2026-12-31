package configread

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
	workspaceFolder            = "--workspace-folder"
	includeMergedConfiguration = "--include-merged-configuration"
	configFlag                 = "--config"
	jsonFormat                 = "json"
	textFormat                 = "text"
	planCmd                    = "plan"
	resultFormat               = "--result-format"
)

const (
	flagContainerID = "--container-id"
)

const (
	cmdConfig = "config"
	cmdRead   = "read"
)

var _ = ginkgo.Describe("config plan command", ginkgo.Label("config-read"), func() {
	ginkgo.It("accepts one local folder without running hooks", func(ctx context.Context) {
		initialDir, err := os.Getwd()
		framework.ExpectNoError(err)
		f := framework.NewDefaultFramework(initialDir + "/bin")
		dir := filepath.Join(ginkgo.GinkgoT().TempDir(), "folder with spaces")
		framework.ExpectNoError(os.Mkdir(dir, 0o750))
		marker := filepath.Join(dir, "hook-ran")
		content, err := json.Marshal(
			map[string]string{"image": "example", "initializeCommand": "touch '" + marker + "'"},
		)
		framework.ExpectNoError(err)
		framework.ExpectNoError(os.WriteFile(filepath.Join(dir, "custom.json"), content, 0o600))
		for _, format := range []string{jsonFormat, textFormat} {
			positional, positionalErr, err := f.ExecCommandCapture(
				ctx,
				[]string{
					cmdConfig,
					planCmd,
					dir,
					configFlag,
					"custom.json",
					resultFormat,
					format,
				},
			)
			framework.ExpectNoError(err)
			flagged, flaggedErr, err := f.ExecCommandCapture(
				ctx,
				[]string{
					cmdConfig,
					planCmd,
					workspaceFolder,
					dir,
					configFlag,
					"custom.json",
					resultFormat,
					format,
				},
			)
			framework.ExpectNoError(err)
			gomega.Expect(positional).To(gomega.Equal(flagged))
			gomega.Expect(positionalErr).To(gomega.Equal(flaggedErr))
			gomega.Expect(positional + positionalErr).
				To(gomega.ContainSubstring("initializeCommand"))
		}
		_, err = os.Stat(marker)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
		for _, args := range [][]string{
			{cmdConfig, planCmd},
			{cmdConfig, planCmd, ""},
			{cmdConfig, planCmd, dir, workspaceFolder, dir},
			{cmdConfig, planCmd, dir, dir},
		} {
			_, _, err = f.ExecCommandCapture(ctx, args)
			gomega.Expect(err).To(gomega.HaveOccurred())
		}
		framework.ExpectNoError(os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{"), 0o600))
		_, _, err = f.ExecCommandCapture(
			ctx,
			[]string{cmdConfig, planCmd, dir, configFlag, "bad.json"},
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
	ginkgo.It(
		"groups declared startup hooks around the connection boundary",
		func(ctx context.Context) {
			initialDir, err := os.Getwd()
			framework.ExpectNoError(err)
			f := framework.NewDefaultFramework(initialDir + "/bin")
			dir := ginkgo.GinkgoT().TempDir()
			content := `{"image":"private-image","hostRequirements":{"cpus":2},` +
				`"initializeCommand":"private-hook","postStartCommand":"private-hook","waitFor":"postCreateCommand"}`
			framework.ExpectNoError(
				os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(content), 0o600),
			)
			stdout, stderr, err := f.ExecCommandCapture(
				ctx,
				[]string{cmdConfig, planCmd, dir, resultFormat, textFormat},
			)
			framework.ExpectNoError(err)
			gomega.Expect(stdout).To(gomega.ContainSubstring("Host requirements: CPUs: 2"))
			gomega.Expect(stdout).To(gomega.ContainSubstring("waitFor: postCreateCommand\n" +
				"Before connection: initializeCommand (host)\nAfter connection: postStartCommand (container)"))
			gomega.Expect(stdout).To(gomega.ContainSubstring("Features, image metadata"))
			gomega.Expect(stdout + stderr).NotTo(gomega.ContainSubstring("private-"))
			gomega.Expect(stdout).NotTo(gomega.ContainSubstring("onCreateCommand"))
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)
	ginkgo.It("previews startup without exposing configuration values", func(ctx context.Context) {
		initialDir, err := os.Getwd()
		framework.ExpectNoError(err)
		f := framework.NewDefaultFramework(initialDir + "/bin")
		dir := framework.CopyTestdataNoChdir("tests/configread/testdata")
		stdout, stderr, err := f.ExecCommandCapture(ctx, []string{
			cmdConfig,
			planCmd,
			workspaceFolder,
			dir,
			configFlag,
			"plan.json",
			resultFormat,
			jsonFormat,
		})
		framework.ExpectNoError(err)
		gomega.Expect(stdout).To(gomega.ContainSubstring(`"source":"image"`))
		gomega.Expect(stdout).To(gomega.ContainSubstring(`"waitFor":"postCreateCommand"`))
		for _, value := range []string{"private-hook", "private-value", "private-mount", "example-private-image"} {
			gomega.Expect(stdout + stderr).NotTo(gomega.ContainSubstring(value))
		}
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})

var _ = ginkgo.Describe("config read command", ginkgo.Label("config-read"), func() {
	var initialDir string

	ginkgo.BeforeEach(func() {
		var err error
		initialDir, err = os.Getwd()
		framework.ExpectNoError(err)
	})

	ginkgo.It("outputs valid JSON with expected fields", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")
		tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata")

		result, err := f.ExecCommandJSON(ctx, []string{
			cmdConfig, cmdRead,
			workspaceFolder, tempDir,
		})
		framework.ExpectNoError(err)

		gomega.Expect(result).To(gomega.HaveKey("configuration"))
		gomega.Expect(result).To(gomega.HaveKey("workspace"))

		config, ok := result["configuration"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "configuration should be an object")
		gomega.Expect(config).To(gomega.HaveKeyWithValue("name", "Test Read Configuration"))
		gomega.Expect(config).To(
			gomega.HaveKeyWithValue("image", "ghcr.io/devsy-org/test-images/base:ubuntu"),
		)
		gomega.Expect(config).To(gomega.HaveKey("features"))
		gomega.Expect(config).To(
			gomega.HaveKeyWithValue("remoteUser", "vscode"),
		)

		ws, ok := result["workspace"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "workspace should be an object")
		gomega.Expect(ws).To(gomega.HaveKey("workspaceFolder"))

		gomega.Expect(result).NotTo(gomega.HaveKey("features"),
			"features should not appear without --include-features-configuration")
		gomega.Expect(result).NotTo(gomega.HaveKey("mergedConfiguration"),
			"merged config should not appear without --include-merged-configuration")
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("includes features with --include-features-configuration", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")
		tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata")

		result, err := f.ExecCommandJSON(ctx, []string{
			cmdConfig, cmdRead,
			workspaceFolder, tempDir,
			"--include-features-configuration",
		})
		framework.ExpectNoError(err)

		gomega.Expect(result).To(gomega.HaveKey("features"))
		features, ok := result["features"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "features should be an object")
		gomega.Expect(features).To(
			gomega.HaveKey("ghcr.io/devcontainers/features/node:1"),
		)
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("includes merged configuration with --include-merged-configuration",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata")

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				workspaceFolder, tempDir,
				includeMergedConfiguration,
			})
			framework.ExpectNoError(err)

			gomega.Expect(result).To(gomega.HaveKey("mergedConfiguration"))
			merged, ok := result["mergedConfiguration"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "mergedConfiguration should be an object")
			gomega.Expect(merged).To(
				gomega.HaveKeyWithValue("remoteUser", "vscode"),
			)
			gomega.Expect(merged).To(
				gomega.HaveKeyWithValue("image", "ghcr.io/devsy-org/test-images/base:ubuntu"),
			)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("keeps distinct mounts with equals signs in their paths", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")
		dir := ginkgo.GinkgoT().TempDir()
		writePlanFixture(dir, planRootFile, `{"image":"example","mounts":[
			"type=bind,source=/branch=one,target=/work=one",
			"type=bind,src=/branch=two,dst=/work=two"
		]}`)
		result, err := f.ExecCommandJSON(ctx, []string{
			cmdConfig, cmdRead, workspaceFolder, dir, includeMergedConfiguration,
		})
		framework.ExpectNoError(err)
		for _, key := range []string{"configuration", "mergedConfiguration"} {
			gomega.Expect(result[key]).To(gomega.HaveKeyWithValue("mounts", gomega.ConsistOf(
				map[string]any{"type": "bind", "source": "/branch=one", "target": "/work=one"},
				map[string]any{"type": "bind", "source": "/branch=two", "target": "/work=two"},
			)))
		}
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("fails with missing workspace folder", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")

		_, _, err := f.ExecCommandCapture(ctx, []string{
			cmdConfig, cmdRead,
			workspaceFolder, "/nonexistent/path/that/does/not/exist",
		})
		framework.ExpectError(err)
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("fails without --workspace-folder flag", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")

		_, _, err := f.ExecCommandCapture(ctx, []string{
			cmdConfig, cmdRead,
		})
		framework.ExpectError(err)
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("expands forwardPorts range syntax in merged configuration",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata-port-range")

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				workspaceFolder, tempDir,
				includeMergedConfiguration,
			})
			framework.ExpectNoError(err)

			merged, ok := result["mergedConfiguration"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())

			portsRaw, ok := merged["forwardPorts"].([]any)
			gomega.Expect(ok).To(
				gomega.BeTrue(),
				"forwardPorts should be an array",
			)

			var ports []string
			for _, p := range portsRaw {
				s, ok := p.(string)
				gomega.Expect(ok).To(gomega.BeTrue())
				ports = append(ports, s)
			}

			gomega.Expect(ports).To(gomega.ContainElement("8080"))
			gomega.Expect(ports).To(gomega.ContainElement("3000"))
			gomega.Expect(ports).To(gomega.ContainElement("3005"))
			gomega.Expect(ports).To(gomega.HaveLen(7))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("preserves otherPortsAttributes in merged configuration",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata-port-attributes")

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				workspaceFolder, tempDir,
				includeMergedConfiguration,
			})
			framework.ExpectNoError(err)

			merged, ok := result["mergedConfiguration"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())

			pa, ok := merged["portsAttributes"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "portsAttributes should be present")
			entry, ok := pa["8080"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(entry["label"]).To(gomega.Equal("web"))
			gomega.Expect(entry["onAutoForward"]).To(gomega.Equal("silent"))

			opa, ok := merged["otherPortsAttributes"].(map[string]any)
			gomega.Expect(ok).To(
				gomega.BeTrue(),
				"otherPortsAttributes should be present in merged config",
			)
			gomega.Expect(opa["onAutoForward"]).To(gomega.Equal("ignore"))
			gomega.Expect(opa["label"]).To(gomega.Equal("default"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	// Size-limit warning tested via unit test in metadata_test.go - impractical to generate >100KB metadata in E2E.

	ginkgo.It("preserves containerEnv in configuration output", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")
		tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata-container-env")

		result, err := f.ExecCommandJSON(ctx, []string{
			cmdConfig, cmdRead,
			workspaceFolder, tempDir,
		})
		framework.ExpectNoError(err)

		config, ok := result["configuration"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "configuration should be an object")

		cenv, ok := config["containerEnv"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "containerEnv should be an object")
		gomega.Expect(cenv).To(gomega.HaveKeyWithValue("TEST_META_VAR", "meta-test-value"))
		gomega.Expect(cenv).To(gomega.HaveKeyWithValue("ANOTHER_VAR", "another-value"))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("preserves containerEnv in merged configuration", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")
		tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata-container-env")

		result, err := f.ExecCommandJSON(ctx, []string{
			cmdConfig, cmdRead,
			workspaceFolder, tempDir,
			includeMergedConfiguration,
		})
		framework.ExpectNoError(err)

		merged, ok := result["mergedConfiguration"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "mergedConfiguration should be an object")

		cenv, ok := merged["containerEnv"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "containerEnv should be present in merged config")
		gomega.Expect(cenv).To(gomega.HaveKeyWithValue("TEST_META_VAR", "meta-test-value"))
		gomega.Expect(cenv).To(gomega.HaveKeyWithValue("ANOTHER_VAR", "another-value"))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("preserves hostRequirements in configuration output", func(ctx context.Context) {
		f := framework.NewDefaultFramework(initialDir + "/bin")
		tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata-host-requirements")

		result, err := f.ExecCommandJSON(ctx, []string{
			cmdConfig, cmdRead,
			workspaceFolder, tempDir,
		})
		framework.ExpectNoError(err)

		config, ok := result["configuration"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "configuration should be an object")

		hr, ok := config["hostRequirements"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "hostRequirements should be an object")
		gomega.Expect(hr["cpus"]).To(gomega.BeEquivalentTo(4))
		gomega.Expect(hr["memory"]).To(gomega.Equal("8gb"))
		gomega.Expect(hr["storage"]).To(gomega.Equal("32gb"))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("should read configuration using custom id-label",
		func(ctx context.Context) {
			tempDir := framework.CopyTestdataNoChdir("tests/configread/testdata-id-label")

			f, err := framework.SetupDockerProvider(initialDir+"/bin", "docker")
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, tempDir)

			err = f.DevsyUp(ctx, tempDir,
				"--id-label", "devsy.readconfig.test=custom")
			framework.ExpectNoError(err)

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				"--id-label", "devsy.readconfig.test=custom",
				includeMergedConfiguration,
			})
			framework.ExpectNoError(err)

			gomega.Expect(result).To(gomega.HaveKey("configuration"))
			gomega.Expect(result).To(gomega.HaveKey("mergedConfiguration"))

			ws, ok := result["workspace"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "workspace should be an object")
			gomega.Expect(ws).To(gomega.HaveKey("workspaceFolder"))
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("reads configuration from a running container via --container-id",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")

			metadataLabel := `[{"containerEnv":{"BASE":"yes","MODE":"base"},` +
				`"portsAttributes":{"8080":{"protocol":"https"}}},` +
				`{"remoteUser":"testuser","containerEnv":{"MODE":"project"},` +
				`"portsAttributes":{"8080":{"label":"preview"}},` +
				`"customizations":{"vscode":{"extensions":["ms-python.python"]}}}]`
			out, err := exec.CommandContext(ctx, "docker", "run", "-d",
				"--label", "devcontainer.metadata="+metadataLabel,
				"ghcr.io/devsy-org/test-images/base:ubuntu",
				"sleep", "infinity",
			).Output()
			framework.ExpectNoError(err)
			containerID := strings.TrimSpace(string(out))
			ginkgo.DeferCleanup(func() {
				args := []string{"rm", "-f", containerID}
				cmd := exec.Command("docker", args...) // #nosec G204
				_ = cmd.Run()
			})

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				flagContainerID, containerID, includeMergedConfiguration,
			})
			framework.ExpectNoError(err)

			gomega.Expect(result).To(gomega.HaveKey("configuration"))
			gomega.Expect(result).To(gomega.HaveKey("workspace"))

			config, ok := result["configuration"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "configuration should be an object")
			gomega.Expect(config).To(gomega.HaveKeyWithValue("remoteUser", "testuser"))
			gomega.Expect(result["mergedConfiguration"]).To(gomega.HaveKeyWithValue("containerEnv",
				gomega.Equal(map[string]any{"BASE": "yes", "MODE": "project"})))
			gomega.Expect(result["mergedConfiguration"]).
				To(gomega.HaveKeyWithValue(
					"portsAttributes",
					gomega.HaveKeyWithValue(
						"8080",
						gomega.Equal(map[string]any{"label": "preview"}),
					),
				))

			ws, ok := result["workspace"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "workspace should be an object")
			gomega.Expect(ws).To(gomega.HaveKey("workspaceFolder"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("fails with --container-id when container does not exist",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")

			_, _, err := f.ExecCommandCapture(ctx, []string{
				cmdConfig, cmdRead,
				flagContainerID, "nonexistent-container-id-12345",
			})
			framework.ExpectError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("fails with --container-id when container has no metadata label",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")

			// The base test image bakes a devcontainer.metadata label into
			// the image itself, so override it with an empty array to
			// exercise the "no metadata" branch.
			out, err := exec.CommandContext(ctx, "docker", "run", "-d",
				"--label", "devcontainer.metadata=[]",
				"ghcr.io/devsy-org/test-images/base:ubuntu",
				"sleep", "infinity",
			).Output()
			framework.ExpectNoError(err)
			containerID := strings.TrimSpace(string(out))
			ginkgo.DeferCleanup(func() {
				args := []string{"rm", "-f", containerID}
				cmd := exec.Command("docker", args...) // #nosec G204
				_ = cmd.Run()
			})

			stdout, _, err := f.ExecCommandCapture(ctx, []string{
				cmdConfig, cmdRead,
				flagContainerID, containerID,
			})
			if err == nil {
				var result map[string]any
				unmarshalErr := json.Unmarshal([]byte(stdout), &result)
				framework.ExpectNoError(unmarshalErr)
				config, ok := result["configuration"].(map[string]any)
				gomega.Expect(ok).To(gomega.BeTrue())
				gomega.Expect(config).To(gomega.BeEmpty(),
					"configuration should be empty when no metadata label exists")
			}
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("respects --docker-path flag with valid docker path",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")

			metadataLabel := `[{"init":true},{"remoteUser":"dockerpathuser","init":false}]`
			out, err := exec.CommandContext(ctx, "docker", "run", "-d",
				"--label", "devcontainer.metadata="+metadataLabel,
				"ghcr.io/devsy-org/test-images/base:ubuntu",
				"sleep", "infinity",
			).Output()
			framework.ExpectNoError(err)
			containerID := strings.TrimSpace(string(out))
			ginkgo.DeferCleanup(func() {
				args := []string{"rm", "-f", containerID}
				cmd := exec.Command("docker", args...) // #nosec G204
				_ = cmd.Run()
			})

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				flagContainerID, containerID,
				"--docker-path", "docker", includeMergedConfiguration,
			})
			framework.ExpectNoError(err)
			gomega.Expect(result["mergedConfiguration"]).To(gomega.HaveKeyWithValue("init", true))

			config, ok := result["configuration"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(config).To(
				gomega.HaveKeyWithValue("remoteUser", "dockerpathuser"),
			)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("fails with --docker-path pointing to invalid executable",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")

			_, _, err := f.ExecCommandCapture(ctx, []string{
				cmdConfig, cmdRead,
				flagContainerID, "any-container",
				"--docker-path", "/nonexistent/path/to/docker",
			})
			framework.ExpectError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.DescribeTable("resolves shutdownAction per devcontainer spec",
		ginkgo.Label("config-read"),
		func(ctx context.Context, testdataDir, expected string) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			tempDir := framework.CopyTestdataNoChdir(testdataDir)

			result, err := f.ExecCommandJSON(ctx, []string{
				cmdConfig, cmdRead,
				workspaceFolder, tempDir,
				includeMergedConfiguration,
			})
			framework.ExpectNoError(err)

			merged, ok := result["mergedConfiguration"].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue(), "mergedConfiguration should be an object")
			gomega.Expect(merged).To(
				gomega.HaveKeyWithValue("shutdownAction", expected),
			)
		},
		ginkgo.Entry("defaults to stopContainer for image-based config",
			"tests/configread/testdata-shutdown-action",
			"stopContainer",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		),
		ginkgo.Entry("defaults to stopCompose for docker-compose config",
			"tests/configread/testdata-shutdown-action-compose",
			"stopCompose",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		),
		ginkgo.Entry("preserves explicit none",
			"tests/configread/testdata-shutdown-action-explicit",
			"none",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		),
	)
})
