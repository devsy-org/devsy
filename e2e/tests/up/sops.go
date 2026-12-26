package up

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	docker "github.com/devsy-org/devsy/internal/docker"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	sourceSubCmd       = "source"
	sopsE2EPlaintext   = "SUPER_SECRET_TEST_VALUE_7B91"
	sopsE2EMounted     = "mounted-value-77"
	sopsE2EAgeIdentity = "AGE-SECRET-KEY-12UWYSAH2MRDQ5K4EWC4253PDTCSCS32Y5EFQ8TEN2SL3QYU2GN2SG88CZX" // gitleaks:allow
)

var _ = ginkgo.Describe(
	"SOPS secret sources",
	ginkgo.Label("up-provider-docker"),
	func() {
		var dtc *dockerTestContext

		ginkgo.BeforeEach(func(ctx context.Context) {
			var err error
			dtc = &dockerTestContext{}
			dtc.initialDir, err = os.Getwd()
			framework.ExpectNoError(err)

			dtc.dockerHelper = &docker.DockerHelper{DockerCommand: testDockerCommand}
			dtc.f, err = framework.SetupDockerProvider(
				filepath.Join(dtc.initialDir, "bin"),
				testDockerCommand,
			)
			framework.ExpectNoError(err)
		})

		ginkgo.It(
			"injects a registered SOPS source as env and mounted secrets",
			func(ctx context.Context) {
				useSOPSAgeIdentity()
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-sops-source",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)

				registerSOPSSource(ctx, dtc, "sops-e2e", filepath.Join(tempDir, "secrets.enc.yaml"))
				err = dtc.f.DevsyUp(
					ctx,
					tempDir,
					"--secret",
					"sops:sops-e2e/SOPS_E2E_SECRET,target=SOPS_ALIAS",
					"--secret",
					"sops:sops-e2e/TLS_KEY,type=mount,target=tls_key",
				)
				framework.ExpectNoError(err)

				envValue, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/sops-env-check.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(envValue)).To(gomega.Equal(sopsE2EPlaintext))

				mountValue, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/sops-mount-check.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(mountValue)).To(gomega.Equal(sopsE2EMounted))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"starts a project that declares specification secrets without customizations",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-spec-secrets",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)
				secretsFile := filepath.Join(ginkgo.GinkgoT().TempDir(), "secrets.json")
				framework.ExpectNoError(os.WriteFile(
					secretsFile,
					[]byte(`{"SPEC_SECRET":"from-secrets-file"}`),
					0o600,
				))

				framework.ExpectNoError(dtc.f.DevsyUp(ctx, tempDir, "--secrets-file", secretsFile))

				value, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/spec-secret-check.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(value)).To(gomega.Equal("from-secrets-file"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"discovers repository-owned SOPS sources and attached secrets",
			func(ctx context.Context) {
				useSOPSAgeIdentity()
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-sops-project",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)

				err = dtc.f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				value, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/sops-project-check.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(value)).To(gomega.Equal(sopsE2EPlaintext))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
		ginkgo.It(
			"discovers remote Git repository-owned SOPS sources from customizations.devsy",
			func(ctx context.Context) {
				useSOPSAgeIdentity()
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-sops-project",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)

				// Initialize a real Git repository in tempDir
				execGit := func(args ...string) {
					c := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- test helper
					c.Dir = tempDir
					out, gitErr := c.CombinedOutput()
					framework.ExpectNoError(gitErr, string(out))
				}
				execGit("init", "-b", "main")
				execGit("config", "user.name", "Devsy")
				execGit("config", "user.email", "devsy@example.com")
				execGit("add", ".")
				execGit("commit", "-m", "initial commit")

				// Start workspace pointing to the Git repository
				gitURI := "file://" + filepath.ToSlash(tempDir)
				err = dtc.f.DevsyUp(ctx, gitURI)
				framework.ExpectNoError(err)

				value, err := dtc.f.DevsySSH(ctx, tempDir, "cat /tmp/sops-project-check.out")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(value)).To(gomega.Equal(sopsE2EPlaintext))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)

		ginkgo.It(
			"fails closed when SOPS credentials are unavailable without leaking plaintext",
			func(ctx context.Context) {
				useSOPSAgeIdentity()
				tempDir, err := setupWorkspace(
					"tests/up/testdata/docker-sops-source",
					dtc.initialDir,
					dtc.f,
				)
				framework.ExpectNoError(err)

				registerSOPSSource(
					ctx,
					dtc,
					"sops-failure",
					filepath.Join(tempDir, "secrets.enc.yaml"),
				)
				framework.SetEnvForSpec("SOPS_AGE_KEY", "")
				framework.SetEnvForSpec(
					"SOPS_AGE_KEY_FILE",
					filepath.Join(tempDir, "missing-age-key"),
				)

				stdout, stderr, upErr := dtc.f.DevsyUpStreams(
					ctx,
					tempDir,
					"--secret",
					"sops:sops-failure/SOPS_E2E_SECRET",
				)
				gomega.Expect(upErr).To(gomega.HaveOccurred())

				combined := strings.Join([]string{stdout, stderr, fmt.Sprint(upErr)}, "\n")
				gomega.Expect(combined).NotTo(gomega.ContainSubstring(sopsE2EPlaintext))
				gomega.Expect(combined).NotTo(gomega.ContainSubstring(sopsE2EMounted))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	},
)

func useSOPSAgeIdentity() {
	framework.RegisterSecret(sopsE2EPlaintext)
	framework.RegisterSecret(sopsE2EMounted)
	framework.SetEnvForSpec("SOPS_AGE_KEY", sopsE2EAgeIdentity)
	framework.UnsetEnvForSpec("SOPS_AGE_KEY_FILE")
	framework.UnsetEnvForSpec("SOPS_AGE_KEY_CMD")
}

func registerSOPSSource(ctx context.Context, dtc *dockerTestContext, name, filePath string) {
	_, _ = dtc.f.ExecCommandOutput(ctx, []string{secretCmd, sourceSubCmd, "remove", name})
	_, err := dtc.f.ExecCommandOutput(
		ctx,
		[]string{secretCmd, sourceSubCmd, "add", "sops", name, filePath},
	)
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(func() {
		_, _ = dtc.f.ExecCommandOutput(ctx, []string{secretCmd, sourceSubCmd, "remove", name})
	})
}
