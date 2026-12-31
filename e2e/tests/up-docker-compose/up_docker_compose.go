//go:build linux || darwin || unix

package up

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/compose"
	docker "github.com/devsy-org/devsy/internal/docker"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	userValue = "--user"
	root      = "root"
)

const (
	composeSecretCommand       = "secret"
	composeSecretSetCommand    = "set"
	composeSecretDeleteCommand = "delete"
	composeSecretValueFlag     = "--value"
	composeFileSecretsDir      = "/run/secrets"
)

var _ = ginkgo.Describe(
	"devsy up docker compose test suite",
	ginkgo.Label("up-docker-compose"),
	func() {
		var tc *testContext

		ginkgo.BeforeEach(func(_ context.Context) {
			var err error
			tc = &testContext{}
			tc.initialDir, err = os.Getwd()
			framework.ExpectNoError(err)

			tc.dockerHelper = &docker.DockerHelper{DockerCommand: dockerValue}
			tc.composeHelper, err = compose.NewComposeHelper(tc.dockerHelper)
			framework.ExpectNoError(err)

			tc.f, err = framework.SetupDockerProvider(tc.initialDir+"/bin", dockerValue)
			framework.ExpectNoError(err)
		})

		ginkgo.It(
			"rejects a Compose project collision without changing the owner's container",
			func(ctx context.Context) { tc.verifyComposeProjectCollision(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"keeps the workspace when Compose down leaves an orphan",
			func(ctx context.Context) { tc.verifyComposeOrphan(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"recovers a missing Compose service without abandoning its helper",
			func(ctx context.Context) { tc.verifyComposeProjectSwitch(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"keeps a partial Compose project until its last helper is gone",
			func(ctx context.Context) { tc.verifyPartialComposeRetry(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"keeps a partial Compose project when requested volume removal cannot be verified",
			func(ctx context.Context) { tc.verifyPartialComposeVolumes(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"preserves a partial Compose project with a network limit",
			func(ctx context.Context) { tc.verifyPartialLimitedCompose(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"leaves a partial Compose project running on forced deletion",
			func(ctx context.Context) { tc.verifyPartialComposeForce(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"retries workspace replacement after a missing Compose file is restored",
			func(ctx context.Context) { tc.verifyComposeReplacementRetry(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"retries deletion after a missing Compose file is restored",
			func(ctx context.Context) { tc.verifyComposeDeleteRetry(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"protects an existing mixed Compose project during stop, delete, recreation and SSH restart",
			func(ctx context.Context) { tc.verifyMixedComposeProject(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"migrates an existing Compose workspace when a terminal secret is attached later",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				contextName := fmt.Sprintf("compose-late-secret-%d", time.Now().UnixNano())
				framework.ExpectNoError(tc.f.DevsyContextCreate(ctx, contextName))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = tc.f.DevsyContextUse(cleanupCtx, "default")
					_ = tc.f.DevsyContextDelete(cleanupCtx, contextName)
				})
				framework.ExpectNoError(tc.f.DevsyContextUse(ctx, contextName))
				framework.ExpectNoError(tc.f.DevsyProviderAdd(
					ctx, dockerValue, "-o", "DOCKER_PATH=docker",
				))
				framework.ExpectNoError(tc.f.DevsyProviderUse(ctx, dockerValue))

				tempDir, workspace, err := tc.setupAndStartWorkspace(
					ctx, "tests/up-docker-compose/testdata/docker-compose",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, tempDir)
				before, err := tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)

				framework.RegisterSecret("sentinel-compose-late-secret")
				secretName := "COMPOSE_SESSION_SECRET"
				_, err = tc.f.ExecCommandOutput(ctx, []string{
					composeSecretCommand,
					composeSecretSetCommand,
					secretName,
					composeSecretValueFlag,
					"sentinel-compose-late-secret",
				})
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func() {
					_, _ = tc.f.ExecCommandOutput(
						context.Background(),
						[]string{composeSecretCommand, composeSecretDeleteCommand, secretName},
					)
				})
				_, err = tc.f.ExecCommandOutput(
					ctx, []string{composeSecretCommand, "attach", secretName},
				)
				framework.ExpectNoError(err)
				secretList, _, err := tc.f.ExecCommandCapture(
					ctx, []string{composeSecretCommand, "list", "--result-format", "json"},
				)
				framework.ExpectNoError(err)
				gomega.Expect(secretList).
					To(gomega.ContainSubstring(`"name": "COMPOSE_SESSION_SECRET"`))
				gomega.Expect(secretList).To(gomega.ContainSubstring(`"attached": true`))

				framework.ExpectNoError(tc.f.DevsyUp(ctx, tempDir))
				after, err := tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(after.ID).NotTo(gomega.Equal(before.ID))
				var sessionMount *container.MountPoint
				for i := range after.Mounts {
					if after.Mounts[i].Destination == "/run/devsy/secrets-env" {
						sessionMount = &after.Mounts[i]
						break
					}
				}
				gomega.Expect(sessionMount).NotTo(gomega.BeNil())
				gomega.Expect(sessionMount.Type).To(gomega.Equal(mount.TypeTmpfs))

				checkFile := `if [ -f /run/devsy/secrets-env/COMPOSE_SESSION_SECRET ]; then ` +
					`if [ "$(cat /run/devsy/secrets-env/COMPOSE_SESSION_SECRET)" = sentinel-compose-late-secret ]; ` +
					`then printf file-attached; else printf file-other; fi; else printf file-absent; fi`
				out, err := tc.f.DevsySSH(ctx, tempDir, checkFile)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("file-attached"))
				out, err = tc.f.DevsySSH(
					ctx,
					tempDir,
					`case "$COMPOSE_SESSION_SECRET" in `+
						`sentinel-compose-late-secret) printf attached;; base-value) printf base;; `+
						`'') printf absent;; *) printf other;; esac`,
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("attached"))
				mode, err := tc.f.DevsySSH(
					ctx,
					tempDir,
					"stat -c %a /run/devsy/secrets-env/COMPOSE_SESSION_SECRET",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(mode)).To(gomega.Equal("600"))
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"refreshes saved Compose files for a new file secret after the app container is removed",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				tempDir, workspace, err := tc.setupAndStartWorkspace(
					ctx,
					"tests/up-docker-compose/testdata/docker-compose-shutdown-action-container",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, tempDir)

				before, err := tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(before.Mounts).NotTo(gomega.ContainElement(gomega.Satisfy(
					func(mount container.MountPoint) bool {
						return mount.Destination == composeFileSecretsDir
					},
				)))
				projectName, err := composeProjectForWorkspace(
					ctx, tc.dockerHelper, tc.composeHelper, workspace.UID,
				)
				framework.ExpectNoError(err)
				appIDs, _ := tc.findAppAndSidecar(ctx, workspace.UID)
				framework.ExpectNoError(tc.dockerHelper.Stop(ctx, appIDs[0]))
				framework.ExpectNoError(tc.dockerHelper.Remove(ctx, appIDs[0]))
				projectFiles, err := tc.composeHelper.FindProjectFiles(ctx, projectName)
				framework.ExpectNoError(err)
				gomega.Expect(projectFiles).NotTo(gomega.BeEmpty())

				framework.RegisterSecret("sentinel-compose-missing-app")
				secretName := "COMPOSE_MISSING_APP_FILE_SECRET"
				_, err = tc.f.ExecCommandOutput(ctx, []string{
					composeSecretCommand,
					composeSecretSetCommand,
					secretName,
					composeSecretValueFlag,
					"sentinel-compose-missing-app",
				})
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func() {
					_, _ = tc.f.ExecCommandOutput(
						context.Background(),
						[]string{composeSecretCommand, composeSecretDeleteCommand, secretName},
					)
				})
				framework.ExpectNoError(tc.f.DevsyUp(
					ctx, tempDir, "--secret", secretName+",type=mount,target=missing_app_secret",
				))

				after, err := tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(after.ID).NotTo(gomega.Equal(before.ID))
				gomega.Expect(after.Mounts).To(gomega.ContainElement(gomega.Satisfy(
					func(mount container.MountPoint) bool {
						return mount.Destination == composeFileSecretsDir && mount.Type == "tmpfs"
					},
				)))
				out, err := tc.f.DevsySSH(
					ctx,
					tempDir,
					"if [ -s /run/secrets/missing_app_secret ]; then printf present; else printf absent; fi",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("present"))
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"injects attached terminal secrets through a tmpfs mount",
			func(ctx context.Context) {
				framework.UseFileSecretsBackend()
				contextName := fmt.Sprintf("compose-secret-%d", time.Now().UnixNano())
				framework.ExpectNoError(tc.f.DevsyContextCreate(ctx, contextName))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = tc.f.DevsyContextUse(cleanupCtx, "default")
					_ = tc.f.DevsyContextDelete(cleanupCtx, contextName)
				})
				framework.ExpectNoError(tc.f.DevsyContextUse(ctx, contextName))
				framework.ExpectNoError(tc.f.DevsyProviderAdd(
					ctx, dockerValue, "-o", "DOCKER_PATH=docker",
				))
				framework.ExpectNoError(tc.f.DevsyProviderUse(ctx, dockerValue))

				framework.RegisterSecret("sentinel-compose-secret")
				framework.RegisterSecret("sentinel-compose-file-secret")
				secretName := "COMPOSE_SESSION_SECRET"
				_, err := tc.f.ExecCommandOutput(ctx, []string{
					composeSecretCommand,
					composeSecretSetCommand,
					secretName,
					composeSecretValueFlag,
					"sentinel-compose-secret",
				})
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func() {
					_, _ = tc.f.ExecCommandOutput(
						context.Background(),
						[]string{composeSecretCommand, composeSecretDeleteCommand, secretName},
					)
				})
				_, err = tc.f.ExecCommandOutput(
					ctx, []string{composeSecretCommand, "attach", secretName},
				)
				framework.ExpectNoError(err)

				tempDir, workspace, err := tc.setupAndStartWorkspace(
					ctx, "tests/up-docker-compose/testdata/docker-compose",
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(tc.f.DevsyWorkspaceDelete, tempDir)

				checkStored := `if [ -f /run/devsy/secrets-env/COMPOSE_SESSION_SECRET ] && ` +
					`[ "$(cat /run/devsy/secrets-env/COMPOSE_SESSION_SECRET)" = sentinel-compose-secret ]; ` +
					`then printf present; else printf absent; fi`
				out, err := tc.f.DevsySSH(ctx, tempDir, checkStored)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("present"))

				checkPresent := `if [ "$COMPOSE_SESSION_SECRET" = sentinel-compose-secret ]; ` +
					`then printf present; else printf absent; fi`
				out, err = tc.f.DevsySSH(ctx, tempDir, checkPresent)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("present"))

				containerDetails, err := tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)
				var sessionMount *container.MountPoint
				for i := range containerDetails.Mounts {
					if containerDetails.Mounts[i].Destination == "/run/devsy/secrets-env" {
						sessionMount = &containerDetails.Mounts[i]
						break
					}
				}
				gomega.Expect(sessionMount).NotTo(gomega.BeNil())
				gomega.Expect(sessionMount.Type).To(gomega.Equal(mount.TypeTmpfs))
				mode, err := tc.f.DevsySSH(ctx, tempDir, "stat -c %a /run/devsy/secrets-env")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(mode)).To(gomega.Equal("700"))

				_, err = tc.f.ExecCommandOutput(
					ctx, []string{composeSecretCommand, "detach", secretName},
				)
				framework.ExpectNoError(err)
				framework.ExpectNoError(tc.f.DevsyUpRecreate(ctx, tempDir))
				checkDetached := `case "$COMPOSE_SESSION_SECRET" in ` +
					`sentinel-compose-secret) printf attached;; base-value) printf base;; ` +
					`'') printf absent;; *) printf other;; esac`
				out, err = tc.f.DevsySSH(ctx, tempDir, checkDetached)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("base"))

				mountSentinelName := "COMPOSE_MOUNT_SENTINEL_VALUE"
				_, err = tc.f.ExecCommandOutput(ctx, []string{
					composeSecretCommand,
					composeSecretSetCommand,
					mountSentinelName,
					composeSecretValueFlag,
					"sentinel-compose-file-secret",
				})
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func() {
					_, _ = tc.f.ExecCommandOutput(
						context.Background(),
						[]string{
							composeSecretCommand,
							composeSecretDeleteCommand,
							mountSentinelName,
						},
					)
				})
				framework.ExpectNoError(tc.f.DevsyUp(
					ctx,
					tempDir,
					"--secret",
					mountSentinelName+",type=mount,target=compose_file_secret",
				))
				containerDetails, err = tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)
				gomega.Expect(containerDetails.Mounts).To(gomega.ContainElement(gomega.Satisfy(
					func(mount container.MountPoint) bool {
						return mount.Destination == composeFileSecretsDir && mount.Type == "tmpfs"
					},
				)))
				out, err = tc.f.DevsySSH(
					ctx,
					tempDir,
					`if [ "$(cat /run/secrets/compose_file_secret)" = sentinel-compose-file-secret ]; `+
						`then printf present; else printf absent; fi`,
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("present"))
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It("mounts", func(ctx context.Context) {
			tempDir, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-mounts",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			_, _, err = tc.f.ExecCommandCapture(
				ctx,
				[]string{
					cmdWorkspace,
					cmdSSH,
					flagCommand,
					"touch /home/vscode/mnt1/foo.txt",
					workspace.ID,
					userValue,
					root,
				},
			)
			framework.ExpectNoError(err)

			_, _, err = tc.f.ExecCommandCapture(
				ctx,
				[]string{
					cmdWorkspace,
					cmdSSH,
					flagCommand,
					"echo -n BAR > /home/vscode/mnt1/foo.txt",
					workspace.ID,
					userValue,
					root,
				},
			)
			framework.ExpectNoError(err)

			foo, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/mnt1/foo.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(foo)).To(gomega.Equal("BAR"))

			bar, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/mnt2/bar.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(bar)).To(gomega.Equal("FOO"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("readonly bind mounts", func(ctx context.Context) {
			tempDir, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-mounts-readonly",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			seed, err := tc.f.DevsySSH(ctx, tempDir, "cat /home/vscode/mnt-ro/seed.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(seed)).To(gomega.Equal("SEED"))

			opts, err := tc.f.DevsySSH(
				ctx,
				tempDir,
				"findmnt -n -T /home/vscode/mnt-ro -o OPTIONS",
			)
			framework.ExpectNoError(err)
			gomega.Expect(opts).To(
				gomega.MatchRegexp(`(^|,)ro(,|$)`),
				"readonly bind mount should report ro in findmnt options, got %q",
				strings.TrimSpace(opts),
			)

			_, _, err = tc.f.ExecCommandCapture(
				ctx,
				[]string{
					cmdWorkspace,
					cmdSSH,
					flagCommand,
					"touch /home/vscode/mnt-ro/should-not-write.txt",
					workspace.ID,
					userValue,
					root,
				},
			)
			framework.ExpectError(
				err,
				"writing to a readonly bind mount must fail",
			)

			fsType, err := tc.f.DevsySSH(
				ctx,
				tempDir,
				"findmnt -n -T /home/vscode/scratch -o FSTYPE",
			)
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(fsType)).To(
				gomega.Equal("tmpfs"),
				"tmpfs mount should report fstype tmpfs",
			)

			tmpfsSize, err := tc.f.DevsySSH(
				ctx,
				tempDir,
				"findmnt -n -T /home/vscode/scratch -o SIZE",
			)
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(tmpfsSize)).To(
				gomega.Equal("100M"),
				"tmpfs-size=104857600 should round-trip to 100M",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("port forwarding", func(ctx context.Context) {
			_, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-forward-ports",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			done := make(chan error)

			sshContext, sshCancel := context.WithCancel(context.Background())
			go func() {
				//nolint:gosec // e2e harness command by design
				cmd := exec.CommandContext(
					sshContext,
					filepath.Join(tc.f.DevsyBinDir, tc.f.DevsyBinName),
					cmdWorkspace,
					cmdSSH,
					workspace.ID,
					flagCommand,
					"sleep 30",
				)

				if err := cmd.Start(); err != nil {
					done <- err
					return
				}

				if err := cmd.Wait(); err != nil {
					done <- err
					return
				}

				done <- nil
			}()

			gomega.Eventually(func(g gomega.Gomega) {
				response, err := http.Get("http://localhost:8080")
				g.Expect(err).NotTo(gomega.HaveOccurred())

				body, err := io.ReadAll(response.Body)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(body).To(gomega.ContainSubstring("Thank you for using nginx."))
			}).
				WithPolling(1 * time.Second).
				WithTimeout(20 * time.Second).
				Should(gomega.Succeed())

			sshCancel()
			err = <-done

			gomega.Expect(err).To(gomega.Or(
				gomega.MatchError("signal: killed"),
				gomega.MatchError(context.Canceled),
			))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("ssh forward ports support remote service names", func(ctx context.Context) {
			_, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-forward-ports",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			framework.ExpectNoError(err)
			localPort := listener.Addr().(*net.TCPAddr).Port
			framework.ExpectNoError(listener.Close())

			done := make(chan error)
			sshContext, sshCancel := context.WithCancel(context.Background())
			go func() {
				// #nosec G204 -- test command with controlled arguments
				cmd := exec.CommandContext(
					sshContext,
					filepath.Join(tc.f.DevsyBinDir, tc.f.DevsyBinName),
					cmdWorkspace,
					cmdSSH,
					"--forward-ports",
					fmt.Sprintf("%d:nginx:8080", localPort),
					workspace.ID,
				)

				if err := cmd.Start(); err != nil {
					done <- err
					return
				}

				if err := cmd.Wait(); err != nil {
					done <- err
					return
				}

				done <- nil
			}()

			gomega.Eventually(func(g gomega.Gomega) {
				response, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d", localPort))
				g.Expect(err).NotTo(gomega.HaveOccurred())
				defer func() { _ = response.Body.Close() }()

				body, err := io.ReadAll(response.Body)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(body).To(gomega.ContainSubstring("Thank you for using nginx."))
			}).
				WithPolling(1 * time.Second).
				WithTimeout(20 * time.Second).
				Should(gomega.Succeed())

			sshCancel()
			err = <-done

			gomega.Expect(err).To(gomega.Or(
				gomega.MatchError("signal: killed"),
				gomega.MatchError(context.Canceled),
			))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("features", func(ctx context.Context) {
			tempDir, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-features",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			vclusterVersionOutput, err := tc.f.DevsySSH(ctx, tempDir, "vcluster --version")
			framework.ExpectNoError(err)
			gomega.Expect(vclusterVersionOutput).
				To(gomega.ContainSubstring("vcluster version 0.24.1"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It(
			"installs features outside the Compose service context",
			func(ctx context.Context) {
				tempDir, _, err := tc.setupAndStartWorkspace(
					ctx,
					"tests/up-docker-compose/testdata/docker-compose-sibling-features",
				)
				framework.ExpectNoError(err)
				_, err = tc.f.DevsySSH(
					ctx,
					tempDir,
					"test -f /tmp/feature-ready && test -f /service/marker && test ! -e /service/ignored",
				)
				framework.ExpectNoError(err)
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"keeps Dockerfile-specific ignores outside the Compose service context",
			func(ctx context.Context) {
				dir, err := setupWorkspace(
					"tests/up-docker-compose/testdata/docker-compose-sibling-features",
					tc.initialDir,
					tc.f,
				)
				framework.ExpectNoError(err)
				service := filepath.Join(dir, "service")
				framework.ExpectNoError(os.WriteFile(
					filepath.Join(service, "Dockerfile.dockerignore"), []byte("marker\n"), 0o600,
				))
				framework.ExpectNoError(tc.f.DevsyUp(ctx, dir))
				_, err = tc.f.DevsySSH(
					ctx,
					dir,
					"test -f /tmp/feature-ready && test ! -e /service/marker && test -f /service/ignored",
				)
				framework.ExpectNoError(err)
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"overlay feature lifecycle survives SSH restarts without the overlay",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up-docker-compose/testdata/docker-compose-overlay-features",
					tc.initialDir,
					tc.f,
				)
				framework.ExpectNoError(err)
				workspace, err := devsyUpAndFindWorkspace(
					ctx, tc.f, tempDir,
					"--devcontainer-overlay",
					filepath.Join(tempDir, "overlay", "extra.json"),
				)
				framework.ExpectNoError(err)

				for _, marker := range []string{"base-feature-installed", "overlay-feature-installed"} {
					_, err = tc.f.DevsySSH(ctx, tempDir, "test -f /tmp/"+marker)
					framework.ExpectNoError(err)
				}

				installedOption, err := tc.f.DevsySSH(
					ctx,
					tempDir,
					"cat /tmp/overlay-feature-option",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(installedOption)).To(gomega.Equal("first"))
				before, err := tc.getAppContainer(ctx, workspace)
				framework.ExpectNoError(err)
				ginkgo.GinkgoWriter.Printf(
					"creation container=%s image=%s\n",
					before.ID,
					before.Image,
				)
				overlayPath := filepath.Join(tempDir, "overlay", "extra.json")
				// #nosec G304 -- overlayPath is inside the test-owned temporary workspace.
				originalOverlay, err := os.ReadFile(overlayPath)
				framework.ExpectNoError(err)
				changedOverlay := `{
  "features": {"./features/overlay-feature": {"marker": "second"}},
  "initializeCommand": "touch feature-drift-initialize"
}`
				framework.ExpectNoError(os.WriteFile(overlayPath, []byte(changedOverlay), 0o600))
				stdout, stderr, err := tc.f.ExecCommandCapture(ctx, []string{
					"workspace",
					"up",
					tempDir,
					"--ide",
					"none",
					"--devcontainer-overlay",
					overlayPath,
				})
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(stdout + stderr).To(gomega.ContainSubstring("--recreate"))
				_, err = os.Stat(filepath.Join(tempDir, "feature-drift-initialize"))
				gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
				framework.ExpectNoError(os.WriteFile(overlayPath, originalOverlay, 0o600))
				framework.ExpectNoError(
					tc.f.DevsyUp(ctx, tempDir, "--devcontainer-overlay", overlayPath),
				)
				framework.ExpectNoError(os.Remove(overlayPath))
				for start := 1; start <= 2; start++ {
					if start == 2 {
						framework.ExpectNoError(tc.f.DevsyWorkspaceStop(ctx, tempDir))
						composePath := filepath.Join(tempDir, "docker-compose.yaml")
						// #nosec G304 -- composePath is inside the test-owned temporary workspace.
						contents, err := os.ReadFile(composePath)
						framework.ExpectNoError(err)
						contents = []byte("name: renamed-after-creation\n" +
							strings.ReplaceAll(string(contents), "sleep infinity", "sleep 600"),
						)
						framework.ExpectNoError(os.WriteFile(composePath, contents, 0o600))
					}
					for _, name := range []string{"base", "overlay", "runtime-overlay"} {
						count, err := tc.f.DevsySSH(ctx, tempDir, "wc -l < /tmp/"+name+"-starts")
						framework.ExpectNoError(err)
						gomega.Expect(strings.TrimSpace(count)).To(gomega.Equal(fmt.Sprint(start)))
					}
					after, err := tc.getAppContainer(ctx, workspace)
					framework.ExpectNoError(err)
					gomega.Expect(after.ID).To(gomega.Equal(before.ID))
					gomega.Expect(after.Image).To(gomega.Equal(before.Image))
					gomega.Expect(after.Config.Labels[pkgconfig.DevcontainerMetadataLabel]).
						To(gomega.Equal(before.Config.Labels[pkgconfig.DevcontainerMetadataLabel]))
				}
				tc.verifyMissingComposeOverride(ctx, tempDir, before)
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"structural overlay service changes require recreate and preserve cleanup",
			func(ctx context.Context) {
				tempDir, err := setupWorkspace(
					"tests/up-docker-compose/testdata/docker-compose-structural-overlay",
					tc.initialDir,
					tc.f,
				)
				framework.ExpectNoError(err)
				overlayPath := filepath.Join(tempDir, "overlay", "extra.json")
				workspace, err := devsyUpAndFindWorkspace(
					ctx, tc.f, tempDir,
					"--devcontainer-overlay", overlayPath,
				)
				framework.ExpectNoError(err)
				//nolint:gosec // G304: path is inside the test-owned temporary workspace.
				hostInitMarker, err := os.ReadFile(filepath.Join(tempDir, "overlay-init-marker"))
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(string(hostInitMarker))).
					To(gomega.Equal("overlay-init-ran"))
				expectedWorkspaceMountSource, err := filepath.EvalSymlinks(tempDir)
				framework.ExpectNoError(err)
				appIDs, err := tc.findComposeContainer(ctx, workspace.UID, "app")
				framework.ExpectNoError(err)
				app, err := tc.inspectContainer(ctx, appIDs)
				framework.ExpectNoError(err)
				workspaceMountSource := ""
				for _, containerMount := range app.Mounts {
					if containerMount.Destination == "/workspaces" {
						workspaceMountSource, err = filepath.EvalSymlinks(containerMount.Source)
						framework.ExpectNoError(err)
						break
					}
				}
				gomega.Expect(workspaceMountSource).To(gomega.Equal(expectedWorkspaceMountSource))

				initMarker, err := tc.f.DevsySSH(
					ctx,
					tempDir,
					"cat /workspaces/overlay-init-marker",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(initMarker)).To(gomega.Equal("overlay-init-ran"))
				sidecarMarker, err := tc.f.DevsySSH(ctx, tempDir, "cat /workspaces/sidecar-marker")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(sidecarMarker)).To(gomega.Equal("sidecar-started"))

				sidecarIDs, err := tc.findComposeContainer(ctx, workspace.UID, "sidecar")
				framework.ExpectNoError(err)
				gomega.Expect(sidecarIDs).To(gomega.HaveLen(1))
				sidecar, err := tc.inspectContainer(ctx, sidecarIDs)
				framework.ExpectNoError(err)
				gomega.Expect(sidecar.State.Running).To(gomega.BeTrue())

				//nolint:gosec // G304: fixture path is inside the test-owned temporary workspace.
				contents, err := os.ReadFile(overlayPath)
				framework.ExpectNoError(err)
				alternateConfig := strings.Replace(
					string(contents), `"service": "app"`, `"service": "alternate"`, 1,
				)
				gomega.Expect(alternateConfig).NotTo(gomega.Equal(string(contents)))
				framework.ExpectNoError(os.WriteFile(overlayPath, []byte(alternateConfig), 0o600))
				stdout, stderr, err := tc.f.DevsyUpStreams(
					ctx, tempDir, "--devcontainer-overlay", overlayPath,
				)
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(stdout + "\n" + stderr).To(gomega.ContainSubstring("--recreate"))

				// A rejected config change must leave the selected app and sidecar running.
				initMarker, err = tc.f.DevsySSH(ctx, tempDir, "cat /workspaces/overlay-init-marker")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(initMarker)).To(gomega.Equal("overlay-init-ran"))
				appIDs, err = tc.findComposeContainer(ctx, workspace.UID, "app")
				framework.ExpectNoError(err)
				gomega.Expect(appIDs).To(gomega.HaveLen(1))
				alternateIDs, err := tc.findComposeContainer(ctx, workspace.UID, "alternate")
				framework.ExpectNoError(err)
				gomega.Expect(alternateIDs).To(gomega.BeEmpty())

				err = tc.f.DevsyUp(
					ctx,
					tempDir,
					"--recreate",
					"--devcontainer-overlay",
					overlayPath,
				)
				framework.ExpectNoError(err)
				appIDs, err = tc.findComposeContainer(ctx, workspace.UID, "app")
				framework.ExpectNoError(err)
				gomega.Expect(appIDs).To(gomega.BeEmpty())
				alternateIDs, err = tc.findComposeContainer(ctx, workspace.UID, "alternate")
				framework.ExpectNoError(err)
				gomega.Expect(alternateIDs).To(gomega.HaveLen(1))
				alternate, err := tc.inspectContainer(ctx, alternateIDs)
				framework.ExpectNoError(err)
				gomega.Expect(alternate.State.Running).To(gomega.BeTrue())
				alternateMarker, err := tc.f.DevsySSH(
					ctx,
					tempDir,
					"cat /workspaces/alternate-marker",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(alternateMarker)).
					To(gomega.Equal("alternate-started"))
				sidecarIDs, err = tc.findComposeContainer(ctx, workspace.UID, "sidecar")
				framework.ExpectNoError(err)
				gomega.Expect(sidecarIDs).To(gomega.HaveLen(1))
				sidecarMarker, err = tc.f.DevsySSH(ctx, tempDir, "cat /workspaces/sidecar-marker")
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(sidecarMarker)).To(gomega.Equal("sidecar-started"))

				composePath := filepath.Join(tempDir, "overlay", "docker-compose.yaml")
				replacementPath := filepath.Join(
					tempDir, "overlay", "docker-compose-replacement.yaml",
				)
				//nolint:gosec // G304: fixture path is inside the test-owned temporary workspace.
				composeContents, err := os.ReadFile(composePath)
				framework.ExpectNoError(err)
				framework.ExpectNoError(os.WriteFile(replacementPath, composeContents, 0o600))
				replacementConfig := strings.Replace(
					alternateConfig,
					`"dockerComposeFile": "docker-compose.yaml"`,
					`"dockerComposeFile": ["docker-compose-replacement.yaml"]`,
					1,
				)
				gomega.Expect(replacementConfig).NotTo(gomega.Equal(alternateConfig))
				framework.ExpectNoError(os.WriteFile(overlayPath, []byte(replacementConfig), 0o600))
				stdout, stderr, err = tc.f.DevsyUpStreams(
					ctx, tempDir, "--devcontainer-overlay", overlayPath,
				)
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(stdout + "\n" + stderr).To(gomega.ContainSubstring("--recreate"))

				err = tc.f.DevsyUp(
					ctx,
					tempDir,
					"--recreate",
					"--devcontainer-overlay",
					overlayPath,
				)
				framework.ExpectNoError(err)
				alternateIDs, err = tc.findComposeContainer(ctx, workspace.UID, "alternate")
				framework.ExpectNoError(err)
				gomega.Expect(alternateIDs).To(gomega.HaveLen(1))
				alternate, err = tc.inspectContainer(ctx, alternateIDs)
				framework.ExpectNoError(err)
				invocation := alternate.Config.Labels["devsy.compose.invocation"]
				gomega.Expect(invocation).
					To(gomega.ContainSubstring("docker-compose-replacement.yaml"))
				gomega.Expect(invocation).NotTo(gomega.ContainSubstring(composePath))

				framework.ExpectNoError(os.Remove(overlayPath))
				missingStdout, missingStderr, err := tc.f.DevsyUpStreams(
					ctx,
					tempDir,
					"--recreate",
					"--devcontainer-overlay",
					overlayPath,
				)
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(missingStdout + "\n" + missingStderr).
					To(gomega.ContainSubstring("overlay"))

				framework.ExpectNoError(os.WriteFile(overlayPath, []byte("{"), 0o600))
				corruptStdout, corruptStderr, err := tc.f.DevsyUpStreams(
					ctx,
					tempDir,
					"--recreate",
					"--devcontainer-overlay",
					overlayPath,
				)
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(corruptStdout + "\n" + corruptStderr).
					To(gomega.ContainSubstring("overlay"))

				// Leave the malformed overlay in place so deferred workspace cleanup
				// exercises the invocation recorded at successful creation.
				alternateMarker, err = tc.f.DevsySSH(
					ctx,
					tempDir,
					"cat /workspaces/alternate-marker",
				)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(alternateMarker)).
					To(gomega.Equal("alternate-started"))
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		// Regression guard: a build-backed service with an explicit build.target
		// and features must honor the real Dockerfile. Previously the Dockerfile
		// contents were dropped when a target was set, producing a synthesized
		// "FROM <image> AS <target>" that ignored the requested stage (and broke
		// build-only services that have no top-level image).
		ginkgo.It("features with build target", func(ctx context.Context) {
			tempDir, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-build-target-features",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			// The "dev" stage overwrites the marker, so seeing "dev-stage"
			// proves the real multi-stage Dockerfile (and its target) was built.
			stageMarker, err := tc.f.DevsySSH(ctx, tempDir, "cat /stage-marker.txt")
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(stageMarker)).
				To(gomega.Equal("dev-stage"), "the requested build target stage should be used")

			// The feature must still be installed on top of the targeted stage.
			vclusterVersionOutput, err := tc.f.DevsySSH(ctx, tempDir, "vcluster --version")
			framework.ExpectNoError(err)
			gomega.Expect(vclusterVersionOutput).
				To(gomega.ContainSubstring("vcluster version 0.24.1"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It(
			"uses the requested platform when multiple image variants are cached",
			func(ctx context.Context) { tc.verifyCachedImagePlatforms(ctx) },
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"does not retag shared image when applying features to image backed services",
			func(ctx context.Context) {
				const (
					sourceImage = "ghcr.io/devsy-org/test-images/base:ubuntu" +
						"@sha256:4bcb1b466771b1ba1ea110e2a27daea2f6093f9527fb75ee59703ec89b5561cb"
					sharedImage = "devsy-e2e-compose-shared-base:latest"
				)
				const (
					projectAPath   = "tests/up-docker-compose/testdata/docker-compose-features-shared-image-a"
					projectBPath   = "tests/up-docker-compose/testdata/docker-compose-features-shared-image-b"
					projectAMarker = "/usr/local/share/devsy-e2e-project-a"
					projectBMarker = "/usr/local/share/devsy-e2e-project-b"
				)

				ginkgo.By("resetting the shared base image tag")
				err := tc.resetTaggedImage(ctx, sourceImage, sharedImage)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = tc.dockerHelper.Run(
						cleanupCtx,
						[]string{"image", "rm", "-f", sharedImage},
						docker.Streams{Stdout: io.Discard, Stderr: io.Discard},
					)
				})

				initialImageID, err := tc.inspectImageID(ctx, sharedImage)
				framework.ExpectNoError(err)

				ginkgo.By("starting project A")
				tempDirA, _, err := tc.setupAndStartWorkspace(
					ctx,
					projectAPath,
					flagDebug,
				)
				framework.ExpectNoError(err)

				markerA, err := tc.f.DevsySSH(ctx, tempDirA, "cat "+projectAMarker)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(markerA)).To(gomega.Equal("project-a"))

				imageIDAfterA, err := tc.inspectImageID(ctx, sharedImage)
				framework.ExpectNoError(err)
				gomega.Expect(imageIDAfterA).
					To(gomega.Equal(initialImageID), "shared image tag should stay unchanged after project A")

				err = tc.dockerHelper.Run(
					ctx,
					[]string{
						"run",
						"--rm",
						sharedImage,
						"sh",
						"-c",
						"test ! -e " + projectAMarker,
					},
					docker.Streams{Stdout: io.Discard, Stderr: io.Discard},
				)
				gomega.Expect(err).
					NotTo(gomega.HaveOccurred(), "shared image should not gain project A's marker")

				ginkgo.By("starting project B")
				tempDirB, _, err := tc.setupAndStartWorkspace(
					ctx,
					projectBPath,
					flagDebug,
				)
				framework.ExpectNoError(err)

				markerB, err := tc.f.DevsySSH(ctx, tempDirB, "cat "+projectBMarker)
				framework.ExpectNoError(err)
				gomega.Expect(strings.TrimSpace(markerB)).To(gomega.Equal("project-b"))

				_, err = tc.f.DevsySSH(ctx, tempDirB, "test ! -e "+projectAMarker)
				gomega.Expect(err).
					NotTo(gomega.HaveOccurred(), "project B should not inherit project A's marker")

				imageIDAfterB, err := tc.inspectImageID(ctx, sharedImage)
				framework.ExpectNoError(err)
				gomega.Expect(imageIDAfterB).
					To(gomega.Equal(initialImageID), "shared image tag should stay unchanged after project B")

				_, err = tc.f.DevsySSH(ctx, tempDirA, "test ! -e "+projectBMarker)
				gomega.Expect(err).
					NotTo(gomega.HaveOccurred(), "project A should not inherit project B's marker")
			},
			ginkgo.SpecTimeout(framework.TimeoutVeryLong()),
		)

		ginkgo.It("array based commands", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up-docker-compose/testdata/docker-compose-lifecycle-array",
				tc.initialDir,
				tc.f,
			)
			framework.ExpectNoError(err)

			err = tc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			workspace, err := tc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := tc.dockerHelper.FindContainer(ctx, []string{
				fmt.Sprintf(
					"%s=%s",
					pkgconfig.ComposeProjectLabel,
					tc.composeHelper.GetProjectName(workspace.UID),
				),
				fmt.Sprintf("%s=%s", pkgconfig.ComposeServiceLabel, "app"),
			})
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			//nolint:gosec // test output file inside the temp directory
			initializeCommand, err := os.ReadFile(filepath.Join(tempDir, "initialize-command.out"))
			framework.ExpectNoError(err)
			gomega.Expect(initializeCommand).To(gomega.ContainSubstring("initializeCommand"))

			onCreateCommand, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/on-create-command.out")
			framework.ExpectNoError(err)
			gomega.Expect(onCreateCommand).To(gomega.ContainSubstring("onCreateCommand"))

			updateContentCommand, err := tc.f.DevsySSH(
				ctx,
				tempDir,
				"cat $HOME/update-content-command.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(updateContentCommand).To(gomega.Equal("updateContentCommand"))

			postCreateCommand, err := tc.f.DevsySSH(
				ctx,
				tempDir,
				"cat $HOME/post-create-command.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(postCreateCommand).To(gomega.Equal("postCreateCommand"))

			postStartCommand, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/post-start-command.out")
			framework.ExpectNoError(err)
			gomega.Expect(postStartCommand).To(gomega.Equal("postStartCommand"))

			postAttachCommand, err := tc.f.DevsySSH(
				ctx,
				tempDir,
				"cat $HOME/post-attach-command.out",
			)
			framework.ExpectNoError(err)
			gomega.Expect(postAttachCommand).To(gomega.Equal("postAttachCommand"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("parallel object based commands", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up-docker-compose/testdata/docker-compose-lifecycle-parallel-object",
				tc.initialDir,
				tc.f,
			)
			framework.ExpectNoError(err)

			err = tc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			workspace, err := tc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := tc.dockerHelper.FindContainer(ctx, []string{
				fmt.Sprintf(
					"%s=%s",
					pkgconfig.ComposeProjectLabel,
					tc.composeHelper.GetProjectName(workspace.UID),
				),
				fmt.Sprintf("%s=%s", pkgconfig.ComposeServiceLabel, "app"),
			})
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			parallelA, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/parallel-a.out")
			framework.ExpectNoError(err)
			gomega.Expect(parallelA).To(gomega.Equal("parallelA"))

			parallelB, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/parallel-b.out")
			framework.ExpectNoError(err)
			gomega.Expect(parallelB).To(gomega.Equal("parallelB"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("commands with quotes", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up-docker-compose/testdata/docker-compose-lifecycle-quotes",
				tc.initialDir,
				tc.f,
			)
			framework.ExpectNoError(err)

			err = tc.f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			workspace, err := tc.f.FindWorkspace(ctx, tempDir)
			framework.ExpectNoError(err)

			ids, err := tc.dockerHelper.FindContainer(ctx, []string{
				fmt.Sprintf(
					"%s=%s",
					pkgconfig.ComposeProjectLabel,
					tc.composeHelper.GetProjectName(workspace.UID),
				),
				fmt.Sprintf("%s=%s", pkgconfig.ComposeServiceLabel, "app"),
			})
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			quotedTest, err := tc.f.DevsySSH(ctx, tempDir, "cat $HOME/quoted-test.out")
			framework.ExpectNoError(err)
			gomega.Expect(quotedTest).To(gomega.Equal("quoted value"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("v2 features", func(ctx context.Context) {
			_, ws, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-v2-with-name",
				flagDebug,
			)
			framework.ExpectNoError(err)

			ids, err := tc.findComposeContainer(ctx, ws.UID, "app")
			framework.ExpectNoError(err)
			gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

			var containerDetails []container.InspectResponse
			err = tc.dockerHelper.Inspect(ctx, ids, "container", &containerDetails)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("multiple services", func(ctx context.Context) {
			_, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-multiple-services",
			)
			framework.ExpectNoError(err)

			appIDs, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(appIDs).To(gomega.HaveLen(1), "app container to be created")

			dbIDs, err := tc.findComposeContainer(ctx, workspace.UID,
				"db",
			)
			framework.ExpectNoError(err)
			gomega.Expect(dbIDs).To(gomega.HaveLen(1), "db container to be created")
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("specific services", func(ctx context.Context) {
			_, workspace, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-run-services",
			)
			framework.ExpectNoError(err)

			appIDs, err := tc.findComposeContainer(ctx, workspace.UID,
				"app",
			)
			framework.ExpectNoError(err)
			gomega.Expect(appIDs).To(gomega.HaveLen(1), "app container to be created")

			dbIDs, err := tc.findComposeContainer(ctx, workspace.UID,
				"db",
			)
			framework.ExpectNoError(err)
			gomega.Expect(dbIDs).To(gomega.BeEmpty(), "db container not to be created")
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("invalid runServices returns error", func(ctx context.Context) {
			tempDir, err := setupWorkspace(
				"tests/up-docker-compose/testdata/docker-compose-run-services-invalid",
				tc.initialDir, tc.f,
			)
			framework.ExpectNoError(err)
			_, stderr, err := tc.f.DevsyUpStreams(ctx, tempDir)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).To(gomega.ContainSubstring("nonexistent-service"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("user lookup with no remoteUser", func(ctx context.Context) {
			_, _, err := tc.setupAndStartWorkspace(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-lookup-user",
			)
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("dockerfile with args", func(ctx context.Context) {
			tc.verifyDockerfileBuildArgs(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-dockerfile-args",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("multi-stage dockerfile with args", func(ctx context.Context) {
			tc.verifyDockerfileBuildArgs(
				ctx,
				"tests/up-docker-compose/testdata/docker-compose-dockerfile-args-multistage",
			)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It(
			"shutdownAction stopCompose stops all services",
			func(ctx context.Context) {
				tc.verifyShutdownAction(
					ctx,
					"tests/up-docker-compose/testdata/docker-compose-shutdown-action",
					false,
				)
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)

		ginkgo.It(
			"shutdownAction stopContainer only stops main service",
			func(ctx context.Context) {
				tc.verifyShutdownAction(
					ctx,
					"tests/up-docker-compose/testdata/docker-compose-shutdown-action-container",
					true,
				)
			},
			ginkgo.SpecTimeout(framework.TimeoutLong()),
		)
	},
)

func (tc *testContext) verifyDockerfileBuildArgs(ctx context.Context, fixture string) {
	tempDir, workspace, err := tc.setupAndStartWorkspace(ctx, fixture, flagDebug)
	framework.ExpectNoError(err)

	ids, err := tc.findComposeContainer(ctx, workspace.UID, "app")
	framework.ExpectNoError(err)
	gomega.Expect(ids).To(gomega.HaveLen(1), "1 compose container to be created")

	buildArgs, err := tc.f.DevsySSH(ctx, tempDir, "cat /build-args.txt")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(buildArgs)).
		To(gomega.Equal("ghcr.io/devsy-org/test-images/go:1"))
}

func (tc *testContext) verifyShutdownAction(
	ctx context.Context,
	fixture string,
	expectSidecarRunning bool,
) {
	tempDir, workspace, err := tc.setupAndStartWorkspace(ctx, fixture)
	framework.ExpectNoError(err)

	appIDs, sidecarIDs := tc.findAppAndSidecar(ctx, workspace.UID)

	err = tc.f.DevsyStop(ctx, tempDir)
	framework.ExpectNoError(err)

	appRunning, sidecarRunning := tc.inspectRunningState(ctx, appIDs, sidecarIDs)
	gomega.Expect(appRunning).To(gomega.BeFalse(), "app container should be stopped")
	if expectSidecarRunning {
		gomega.Expect(sidecarRunning).
			To(gomega.BeTrue(), "sidecar container should still be running")
		return
	}
	gomega.Expect(sidecarRunning).To(gomega.BeFalse(), "sidecar container should be stopped")
}
