package up

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	podmanDescribeTitle       = "testing up command for podman provider"
	podmanDockerFixture       = "tests/up/testdata/docker"
	podmanPostStartCountCmd   = "cat $HOME/post-start-count.log"
	podmanPostAttachMarkerLog = ".devsy-post-attach.log"
)

type podmanSuiteConfig struct {
	contextName      string
	setup            func(ctx context.Context, initialDir string) *framework.Framework
	readVariableOut  func(ctx context.Context, f *framework.Framework, tempDir, cmd string) string
	expectEnvVar     func(ctx context.Context, f *framework.Framework, tempDir, envVar, want string)
	expectRestartLog func(ctx context.Context, f *framework.Framework, tempDir string)
	lifecycleTimeout func() time.Duration
}

type podmanSuiteEnv struct {
	initialDir string
	f          *framework.Framework
	cfg        podmanSuiteConfig
}

func rootfulPodmanSuiteConfig() podmanSuiteConfig {
	return podmanSuiteConfig{
		contextName: "with rootful podman",
		setup:       setupRootfulPodman,
		readVariableOut: func(
			ctx context.Context, f *framework.Framework, tempDir, cmd string,
		) string {
			return eventuallySSH(f, ctx, tempDir, cmd)
		},
		expectEnvVar: func(
			ctx context.Context, f *framework.Framework, tempDir, envVar, want string,
		) {
			cmd := fmt.Sprintf("bash -l -c 'echo -n $%s'", envVar)
			gomega.Eventually(func() string {
				out, err := probeSSH(f, ctx, tempDir, cmd)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(out)
			}).WithTimeout(60 * time.Second).WithPolling(2 * time.Second).Should(
				gomega.Equal(want),
			)
		},
		expectRestartLog: func(ctx context.Context, f *framework.Framework, tempDir string) {
			gomega.Eventually(func() int {
				out, err := probeSSH(f, ctx, tempDir, podmanPostStartCountCmd)
				if err != nil {
					return 0
				}
				trimmed := strings.TrimSpace(out)
				if trimmed == "" {
					return 0
				}
				return strings.Count(trimmed, "\n") + 1
			}).WithTimeout(30*time.Second).WithPolling(2*time.Second).Should(
				gomega.Equal(2),
				"postStartCommand should have run again after restart",
			)
		},
		lifecycleTimeout: framework.TimeoutModerate,
	}
}

func rootlessPodmanSuiteConfig() podmanSuiteConfig {
	return podmanSuiteConfig{
		contextName: "with rootless podman",
		setup: func(_ context.Context, initialDir string) *framework.Framework {
			f, err := framework.SetupDockerProvider(initialDir+"/bin", "podman")
			framework.ExpectNoError(err)
			return f
		},
		readVariableOut: func(
			ctx context.Context, f *framework.Framework, tempDir, cmd string,
		) string {
			out, err := f.DevsySSH(ctx, tempDir, cmd)
			framework.ExpectNoError(err)
			return strings.TrimSpace(out)
		},
		expectEnvVar: func(
			ctx context.Context, f *framework.Framework, tempDir, envVar, want string,
		) {
			cmd := fmt.Sprintf("bash -l -c 'echo -n $%s'", envVar)
			out, err := f.DevsySSH(ctx, tempDir, cmd)
			framework.ExpectNoError(err)
			framework.ExpectEqual(out, want)
		},
		expectRestartLog: func(ctx context.Context, f *framework.Framework, tempDir string) {
			out, err := f.DevsySSH(ctx, tempDir, podmanPostStartCountCmd)
			framework.ExpectNoError(err)
			lines := strings.Count(strings.TrimSpace(out), "\n") + 1
			gomega.Expect(lines).To(gomega.Equal(2),
				"postStartCommand should have run again after restart")
		},
		lifecycleTimeout: framework.TimeoutShort,
	}
}

func withPodmanSuite(cfg podmanSuiteConfig, register func(env *podmanSuiteEnv)) {
	env := &podmanSuiteEnv{cfg: cfg}

	ginkgo.BeforeEach(func() {
		var err error
		env.initialDir, err = os.Getwd()
		framework.ExpectNoError(err)
	})

	ginkgo.Context(cfg.contextName, func() {
		ginkgo.BeforeEach(func(ctx context.Context) {
			env.f = cfg.setup(ctx, env.initialDir)
		})

		register(env)
	})
}

func (e *podmanSuiteEnv) upFixture(ctx context.Context, fixture string) string {
	tempDir, err := setupWorkspace(fixture, e.initialDir, e.f)
	framework.ExpectNoError(err)

	err = e.f.DevsyUp(ctx, tempDir)
	framework.ExpectNoError(err)
	return tempDir
}

func (e *podmanSuiteEnv) registerBasicAndBuildSpecs(extraBasic func()) {
	ginkgo.Context("basic", func() {
		ginkgo.It(
			"should start a new workspace with existing image",
			func(ctx context.Context) {
				e.upFixture(ctx, podmanDockerFixture)
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
		if extraBasic != nil {
			extraBasic()
		}
	})

	ginkgo.Context("build", func() {
		ginkgo.It(
			"should start a workspace with a multistage Dockerfile build",
			func(ctx context.Context) {
				e.upFixture(ctx, "tests/up/testdata/docker-with-multi-stage-build")
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"should build and respect overrideCommand false",
			func(ctx context.Context) {
				e.upFixture(ctx, "tests/up/testdata/docker-override-command-false")
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	})
}

func (e *podmanSuiteEnv) registerExecAndCleanupSpecs() {
	ginkgo.Context("agent delivery", func() {
		ginkgo.It(
			"should deliver the agent binary and execute SSH commands",
			func(ctx context.Context) {
				tempDir := e.upFixture(ctx, podmanDockerFixture)
				framework.ExpectNoError(e.f.DevsySSHEchoTestString(ctx, tempDir))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	})

	ginkgo.Context("exec", func() {
		ginkgo.It(
			"should execute commands inside the container via SSH",
			func(ctx context.Context) {
				tempDir := e.upFixture(ctx, podmanDockerFixture)

				out, err := e.f.DevsySSH(ctx, tempDir, "echo -n hello-podman")
				framework.ExpectNoError(err)
				framework.ExpectEqual(out, "hello-podman")

				out, err = e.f.DevsySSH(ctx, tempDir, "pwd")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).NotTo(gomega.BeEmpty())
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	})

	ginkgo.Context("cleanup", func() {
		ginkgo.It(
			"should delete workspace and clean up resources",
			func(ctx context.Context) {
				tempDir, err := framework.CopyToTempDir(podmanDockerFixture)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(framework.CleanupTempDir, e.initialDir, tempDir)

				framework.ExpectNoError(e.f.DevsyUp(ctx, tempDir))

				_, err = e.f.FindWorkspace(ctx, tempDir)
				framework.ExpectNoError(err)

				framework.ExpectNoError(e.f.DevsyWorkspaceDelete(ctx, tempDir))

				_, err = e.f.FindWorkspace(ctx, tempDir)
				framework.ExpectError(err)
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	})
}

func (e *podmanSuiteEnv) verifyVariableSubstitution(ctx context.Context) {
	tempDir, err := setupWorkspaceAndUp(
		ctx,
		e.f,
		workspaceSource{"tests/up/testdata/docker-variables", e.initialDir},
		"--init-env",
		"CUSTOM_VAR=custom_value",
		"--init-env",
		"CUSTOM_IMAGE=ghcr.io/devsy-org/test-images/base:alpine",
	)
	framework.ExpectNoError(err)

	read := func(cmd string) string {
		return e.cfg.readVariableOut(ctx, e.f, tempDir, cmd)
	}

	gomega.Expect(read("cat $HOME/dev-container-id.out")).NotTo(gomega.BeEmpty())
	gomega.Expect(read("cat $HOME/container-env-path.out")).
		To(gomega.ContainSubstring("/usr/local/bin"))
	gomega.Expect(read("cat $HOME/local-env-home.out")).To(gomega.Equal(os.Getenv("HOME")))
	gomega.Expect(framework.CleanString(read("cat $HOME/local-workspace-folder.out"))).
		To(gomega.Equal(framework.CleanString(tempDir)))
	gomega.Expect(read("cat $HOME/local-workspace-folder-basename.out")).
		To(gomega.Equal(filepath.Base(tempDir)))
	gomega.Expect(framework.CleanString(read("cat $HOME/container-workspace-folder.out"))).
		To(gomega.Equal(framework.CleanString(path.Join("/workspaces", filepath.Base(tempDir)))))
	gomega.Expect(read("cat $HOME/container-workspace-folder-basename.out")).
		To(gomega.Equal(filepath.Base(tempDir)))
	gomega.Expect(read("cat $HOME/custom-var.out")).To(gomega.Equal("custom_value"))
	gomega.Expect(read("cat $HOME/custom-image.out")).
		To(gomega.Equal("ghcr.io/devsy-org/test-images/base:alpine"))
}

func (e *podmanSuiteEnv) verifyVariableDefaults(ctx context.Context) {
	tempDir, err := setupWorkspaceAndUp(
		ctx,
		e.f,
		workspaceSource{"tests/up/testdata/docker-variables-defaults", e.initialDir},
	)
	framework.ExpectNoError(err)

	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"cat $HOME/with-default.out", "my_default_value"},
		{"cat $HOME/colon-default.out", "http://proxy:8080"},
		{"cat $HOME/set-var.out", os.Getenv("HOME")},
	} {
		out, err := e.f.DevsySSH(ctx, tempDir, tc.cmd)
		framework.ExpectNoError(err)
		gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(tc.want))
	}
}

func (e *podmanSuiteEnv) verifyMultiDevcontainerSelection(ctx context.Context) {
	tempDir, err := setupWorkspace(
		"tests/up/testdata/docker-multi-devcontainer", e.initialDir, e.f,
	)
	framework.ExpectNoError(err)

	for _, lang := range []string{"python", "go"} {
		err = e.f.DevsyUp(ctx, tempDir, names.Flag(names.DevContainer), "id:"+lang)
		framework.ExpectNoError(err)

		out, err := e.f.DevsySSH(ctx, tempDir, "bash -l -c 'echo -n $DEVCONTAINER_TYPE'")
		framework.ExpectNoError(err)
		framework.ExpectEqual(out, lang)

		framework.ExpectNoError(e.f.DevsyWorkspaceDelete(ctx, tempDir))
	}
}

func (e *podmanSuiteEnv) registerConfigurationSpecs(extraConfig func()) {
	ginkgo.Context("configuration", func() {
		ginkgo.It("should substitute variables", func(ctx context.Context) {
			e.verifyVariableSubstitution(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It("should substitute variables with defaults", func(ctx context.Context) {
			e.verifyVariableDefaults(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It("should merge extra devcontainer config", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up/testdata/docker-extra-devcontainer", e.initialDir, e.f,
			)
			framework.ExpectNoError(err)

			extraPath := path.Join(tempDir, "extra.json")
			err = e.f.DevsyUp(ctx, tempDir, names.Flag(names.DevContainerOverlay), extraPath)
			framework.ExpectNoError(err)

			e.cfg.expectEnvVar(ctx, e.f, tempDir, "BASE_VAR", "base_value")
			e.cfg.expectEnvVar(ctx, e.f, tempDir, "EXTRA_VAR", "extra_value")

			framework.ExpectNoError(e.f.DevsyWorkspaceDelete(ctx, tempDir))
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

		ginkgo.It(
			"should override with extra devcontainer config",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-extra-override", e.initialDir, e.f,
				)
				framework.ExpectNoError(err)

				extraPath := path.Join(tempDir, "override.json")
				err = e.f.DevsyUp(ctx, tempDir, names.Flag(names.DevContainerOverlay), extraPath)
				framework.ExpectNoError(err)

				out, err := e.f.DevsySSH(ctx, tempDir, "cat /tmp/test-var.out")
				framework.ExpectNoError(err)
				framework.ExpectEqual(strings.TrimSpace(out), "overridden_value")

				framework.ExpectNoError(e.f.DevsyWorkspaceDelete(ctx, tempDir))
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		ginkgo.It(
			"should select from multiple devcontainers",
			func(ctx context.Context) {
				e.verifyMultiDevcontainerSelection(ctx)
			},
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
		)

		if extraConfig != nil {
			extraConfig()
		}
	})
}

func (e *podmanSuiteEnv) expectAlpineCustomImage(ctx context.Context, fixture string) {
	tempDir, err := setupWorkspaceAndUp(
		ctx,
		e.f,
		workspaceSource{fixture, e.initialDir},
		"--devcontainer-image",
		"ghcr.io/devsy-org/test-images/base:alpine",
	)
	framework.ExpectNoError(err)

	out, err := e.f.DevsySSH(ctx, tempDir, "grep ^ID= /etc/os-release")
	framework.ExpectNoError(err)
	framework.ExpectEqual(out, "ID=alpine\n")
}

func (e *podmanSuiteEnv) registerFeaturesSpecs() {
	ginkgo.Context("features", func() {
		ginkgo.It("should mount volumes", func(ctx context.Context) {
			tempDir, err := setupWorkspaceAndUp(
				ctx,
				e.f,
				workspaceSource{"tests/up/testdata/docker-mounts", e.initialDir},
				debugFlag,
			)
			framework.ExpectNoError(err)

			foo, err := e.f.DevsySSH(ctx, tempDir, "cat $HOME/mnt1/foo.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(foo)).To(gomega.Equal("BAR"))

			bar, err := e.f.DevsySSH(ctx, tempDir, "cat $HOME/mnt2/bar.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(bar)).To(gomega.Equal("FOO"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("should use custom image", func(ctx context.Context) {
			e.expectAlpineCustomImage(ctx, podmanDockerFixture)
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

		ginkgo.It("should skip build with custom image", func(ctx context.Context) {
			e.expectAlpineCustomImage(ctx, "tests/up/testdata/docker-with-multi-stage-build")
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))
	})
}

func (e *podmanSuiteEnv) verifyWaitForDeferredPostCreate(ctx context.Context) {
	tempDir := e.upFixture(ctx, "tests/up/testdata/docker-waitfor")

	out, err := readLifecycleFile(tempDir, "on-create.out")
	framework.ExpectNoError(err)
	gomega.Expect(out).To(gomega.Equal("onCreateDone"))

	out, err = readLifecycleFile(tempDir, "update-content.out")
	framework.ExpectNoError(err)
	gomega.Expect(out).To(gomega.Equal("updateContentDone"))

	gomega.Eventually(func() (string, error) {
		return readLifecycleFile(tempDir, "deferred.marker")
	}).WithTimeout(30 * time.Second).WithPolling(2 * time.Second).Should(
		gomega.Equal("postCreateDone"),
	)

	envPath, err := readLifecycleFile(tempDir, "deferred-env-path.out")
	framework.ExpectNoError(err)
	gomega.Expect(envPath).To(gomega.ContainSubstring("/usr/local/bin"))
	gomega.Expect(envPath).NotTo(gomega.ContainSubstring("${containerEnv:"))

	gomega.Eventually(func() (string, error) {
		return readLifecycleFile(tempDir, "post-start-deferred.out")
	}).WithTimeout(30 * time.Second).WithPolling(2 * time.Second).Should(
		gomega.Equal("postStartDone"),
	)
}

func (e *podmanSuiteEnv) verifyNonBlockingPostAttach(ctx context.Context) {
	tempDir := e.upFixture(ctx, "tests/up/testdata/docker-post-attach-nonblocking")

	out, err := e.f.DevsySSH(ctx, tempDir, "cat $HOME/post-start.out")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("postStartDone"))

	_, err = e.f.DevsySSH(ctx, tempDir, "cat $HOME/post-attach.out")
	gomega.Expect(err).To(gomega.HaveOccurred(),
		"postAttachCommand must still be blocked on the release marker")

	_, err = e.f.DevsySSH(ctx, tempDir, "touch $HOME/release-post-attach")
	framework.ExpectNoError(err)

	gomega.Eventually(func() string {
		out, err := probeSSH(
			e.f, ctx, tempDir, "cat $HOME/post-attach.out 2>/dev/null",
		)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}).WithTimeout(30 * time.Second).WithPolling(500 * time.Millisecond).Should(
		gomega.Equal("postAttachDone"),
	)
}

func (e *podmanSuiteEnv) registerLifecyclePart1Specs() {
	ginkgo.It(
		"should run postCreateCommand with object syntax",
		func(ctx context.Context) {
			tempDir := e.upFixture(ctx, "tests/up/testdata/docker-postcreate-parallel")

			one, err := e.f.DevsySSH(ctx, tempDir, "cat /tmp/post-create-one.out")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(one)).To(gomega.Equal("postCreateOne"))

			two, err := e.f.DevsySSH(ctx, tempDir, "cat /tmp/post-create-two.out")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(two)).To(gomega.Equal("postCreateTwo"))
		},
		ginkgo.SpecTimeout(e.cfg.lifecycleTimeout()),
	)

	ginkgo.It("should run postStartCommand after restart", func(ctx context.Context) {
		tempDir := e.upFixture(ctx, "tests/up/testdata/docker-post-start-restart")

		out, err := e.f.DevsySSH(ctx, tempDir, podmanPostStartCountCmd)
		framework.ExpectNoError(err)
		lines := strings.Count(strings.TrimSpace(out), "\n") + 1
		gomega.Expect(lines).To(gomega.Equal(1),
			"postStartCommand should have run once after initial up")

		framework.ExpectNoError(e.f.DevsyWorkspaceStop(ctx, tempDir))
		framework.ExpectNoError(e.f.DevsyUp(ctx, tempDir))

		e.cfg.expectRestartLog(ctx, e.f, tempDir)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It(
		"should defer postCreateCommand to background with waitFor",
		e.verifyWaitForDeferredPostCreate,
		ginkgo.SpecTimeout(e.cfg.lifecycleTimeout()),
	)

	ginkgo.It(
		"should make IDE accessible before postAttachCommand completes",
		e.verifyNonBlockingPostAttach,
		ginkgo.SpecTimeout(e.cfg.lifecycleTimeout()),
	)
}

func expectPostAttachCount(tempDir string, want int) {
	gomega.Eventually(func() int {
		count, err := lifecycleMarkerCount(tempDir, podmanPostAttachMarkerLog)
		if err != nil {
			ginkgo.GinkgoWriter.Printf("failed reading post-attach marker: %v\n", err)
			return -1
		}
		return count
	}).WithTimeout(30 * time.Second).WithPolling(250 * time.Millisecond).Should(
		gomega.Equal(want),
	)
}

func (e *podmanSuiteEnv) verifySecretsFileLifecycle(ctx context.Context) {
	framework.RegisterSecret("test-value-12345")
	framework.RegisterSecret("second-secret-42")
	tempDir, err := setupWorkspace(
		"tests/up/testdata/docker-secrets-file", e.initialDir, e.f,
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

	framework.ExpectNoError(e.f.DevsyUp(ctx, tempDir, "--secrets-file", secretsFile))

	out, err := e.f.DevsySSH(ctx, tempDir, "cat /tmp/secret-check.out")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("test-value-12345"))

	out, err = e.f.DevsySSH(ctx, tempDir, "cat /tmp/another-secret-check.out")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("second-secret-42"))
}

func (e *podmanSuiteEnv) registerLifecyclePart2Specs() {
	ginkgo.It(
		"should run postAttachCommand on every attach",
		func(ctx context.Context) {
			tempDir := e.upFixture(ctx, "tests/up/testdata/docker-post-attach-every-time")
			expectPostAttachCount(tempDir, 1)

			framework.ExpectNoError(e.f.DevsyUp(ctx, tempDir))
			expectPostAttachCount(tempDir, 2)
		},
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
	)

	ginkgo.It(
		"should run initializeCommand with object syntax",
		func(ctx context.Context) {
			tempDir, err := setupWorkspaceAndUp(
				ctx,
				e.f,
				workspaceSource{"tests/up/testdata/docker-initcmd-parallel", e.initialDir},
			)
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
		ginkgo.SpecTimeout(e.cfg.lifecycleTimeout()),
	)

	ginkgo.It(
		"should inject secrets-file env into lifecycle commands",
		e.verifySecretsFileLifecycle,
		ginkgo.SpecTimeout(e.cfg.lifecycleTimeout()),
	)
}
