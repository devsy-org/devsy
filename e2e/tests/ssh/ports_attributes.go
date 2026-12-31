package ssh

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
)

const cmdWorkspaceExec = "exec"

func expectPortRespondsPong(port int, msg string) {
	address := net.JoinHostPort("localhost", strconv.Itoa(port))
	gomega.Eventually(func() string {
		conn, err := net.DialTimeout("tcp", address, 3*time.Second)
		if err == nil {
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			buf := make([]byte, 1024)
			n, readErr := conn.Read(buf)
			_ = conn.Close()
			if readErr == nil && n > 0 {
				return string(buf[:n])
			}
		}
		return ""
	}, 60*time.Second, 2*time.Second).Should(gomega.Equal("PONG\n"), msg)
}

var _ = ginkgo.Describe("devsy portsAttributes e2e",
	ginkgo.Label("ssh-ports-attributes"), func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
		})

		ginkgo.It(
			"should forward port with onAutoForward=silent and skip port with onAutoForward=ignore",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
			func(ctx context.Context) {
				framework.SkipOnWindows("skipping on windows")

				tempDir := framework.CopyTestdata("tests/ssh/testdata/ports-attributes", initialDir)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAdd(ctx, "docker")
				err := f.DevsyProviderUse(ctx, "docker")
				framework.ExpectNoError(err)

				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				})

				err = f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				// Start two TCP servers inside the container:
				// - port 9500 (onAutoForward: silent -> should be forwarded)
				// - port 9501 (onAutoForward: ignore -> should NOT be forwarded)
				allowedPort := 9500
				ignoredPort := 9501

				serverCtx, serverCancel := context.WithCancel(ctx)
				defer serverCancel()

				workspaceName := filepath.Base(tempDir)

				// #nosec G204 -- test command with controlled arguments
				server1Cmd := exec.CommandContext(serverCtx, f.DevsyBinDir+"/"+f.DevsyBinName,
					"workspace", "ssh", tempDir, "--command",
					"go run /workspaces/"+workspaceName+"/server.go "+strconv.Itoa(allowedPort),
				)
				err = server1Cmd.Start()
				framework.ExpectNoError(err)

				// #nosec G204 -- test command with controlled arguments
				server2Cmd := exec.CommandContext(serverCtx, f.DevsyBinDir+"/"+f.DevsyBinName,
					"workspace", "ssh", tempDir, "--command",
					"go run /workspaces/"+workspaceName+"/server.go "+strconv.Itoa(ignoredPort),
				)
				err = server2Cmd.Start()
				framework.ExpectNoError(err)

				var wg sync.WaitGroup
				wg.Go(func() { _ = server1Cmd.Wait() })
				wg.Go(func() { _ = server2Cmd.Wait() })

				// Start port forwarding via SSH (auto-forwarding is enabled by default)
				portForwardCtx, cancelPort := context.WithTimeout(ctx, 60*time.Second)
				defer cancelPort()
				wg.Go(func() {
					_ = f.DevsyPortTest(portForwardCtx, strconv.Itoa(allowedPort), tempDir)
				})

				ginkgo.DeferCleanup(func() {
					serverCancel()
					cancelPort()
					wg.Wait()
				})

				// Port 9500 should be reachable (onAutoForward=silent, label=TestService)
				expectPortRespondsPong(
					allowedPort,
					"Port 9500 (onAutoForward=silent, label=TestService) should be forwarded",
				)

				// Port 9501 should NOT be reachable locally (onAutoForward=ignore)
				ignoredAddr := net.JoinHostPort("localhost", strconv.Itoa(ignoredPort))
				gomega.Consistently(func() bool {
					conn, err := net.DialTimeout("tcp", ignoredAddr, 1*time.Second)
					if err != nil {
						return false
					}
					_ = conn.Close()
					return true
				}, 5*time.Second, 1*time.Second).Should(
					gomega.BeFalse(),
					"Port 9501 (onAutoForward=ignore) should NOT be forwarded",
				)
			},
		)

		ginkgo.It(
			"should forward port with notify policy and apply label metadata",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
			func(ctx context.Context) {
				framework.SkipOnWindows("skipping on windows")

				tempDir := framework.CopyTestdata("tests/ssh/testdata/ports-attributes", initialDir)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAdd(ctx, "docker")
				err := f.DevsyProviderUse(ctx, "docker")
				framework.ExpectNoError(err)

				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				})

				err = f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				// Port 9502 has otherPortsAttributes with onAutoForward=notify (should forward)
				notifyPort := 9502

				serverCtx, serverCancel := context.WithCancel(ctx)
				defer serverCancel()

				workspaceName := filepath.Base(tempDir)

				// #nosec G204 -- test command with controlled arguments
				serverCmd := exec.CommandContext(serverCtx, f.DevsyBinDir+"/"+f.DevsyBinName,
					"workspace", "ssh", tempDir, "--command",
					"go run /workspaces/"+workspaceName+"/server.go "+strconv.Itoa(notifyPort),
				)
				err = serverCmd.Start()
				framework.ExpectNoError(err)

				var wg sync.WaitGroup
				wg.Go(func() { _ = serverCmd.Wait() })

				portForwardCtx, cancelPort := context.WithTimeout(ctx, 60*time.Second)
				defer cancelPort()
				wg.Go(func() {
					_ = f.DevsyPortTest(portForwardCtx, strconv.Itoa(notifyPort), tempDir)
				})

				ginkgo.DeferCleanup(func() {
					serverCancel()
					cancelPort()
					wg.Wait()
				})

				// Port 9502 falls through to otherPortsAttributes (onAutoForward=notify)
				// and should be forwarded
				expectPortRespondsPong(
					notifyPort,
					"Port 9502 (otherPortsAttributes onAutoForward=notify) should be forwarded",
				)
			},
		)

		ginkgo.It(
			"matches discovered listeners against command patterns",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
			func(ctx context.Context) {
				framework.SkipOnWindows("skipping on windows")

				tempDir := framework.CopyTestdata("tests/ssh/testdata/ports-attributes", initialDir)
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAdd(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				})
				framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

				allowedPort := 9504
				ignoredPort := 9505
				serverCtx, serverCancel := context.WithCancel(ctx)
				defer serverCancel()
				var wg sync.WaitGroup
				for _, server := range []struct {
					port   int
					marker string
				}{{allowedPort, "allowed-command-marker"}, {ignoredPort, "ignored-command-marker"}} {
					args := []string{
						cmdWorkspace, cmdWorkspaceExec, tempDir, "--", "go", "run", "server.go",
						strconv.Itoa(server.port), server.marker,
					}
					wg.Go(func() { _ = f.ExecCommandStdout(serverCtx, args) })
				}
				ginkgo.DeferCleanup(func() {
					serverCancel()
					wg.Wait()
				})

				for _, port := range []int{allowedPort, ignoredPort} {
					probe := "cat </dev/tcp/localhost/" + strconv.Itoa(port)
					gomega.Eventually(func() (string, error) {
						return f.ExecCommandOutput(ctx, []string{
							cmdWorkspace, cmdWorkspaceExec, tempDir, "--", "bash", "-c", probe,
						})
					}, 60*time.Second, time.Second).Should(gomega.Equal("PONG\n"))
				}

				// #nosec G204 -- test command with controlled arguments
				tunnelCmd := exec.CommandContext(
					serverCtx,
					f.DevsyBinDir+"/"+f.DevsyBinName,
					"internal", "browser-tunnel", "--workspace", tempDir,
					"--forward-ports", "--user", "vscode", "--log-level=info",
				)
				tunnelOutput := gbytes.NewBuffer()
				tunnelCmd.Stdout, tunnelCmd.Stderr = tunnelOutput, tunnelOutput
				framework.ExpectNoError(tunnelCmd.Start())
				wg.Go(func() { _ = tunnelCmd.Wait() })

				gomega.Eventually(tunnelOutput, 30*time.Second, 100*time.Millisecond).
					Should(gbytes.Say("Start port-forwarding on port 9504 .*AllowedMarkerService"))
				expectPortRespondsPong(allowedPort, "command-matched listener should be forwarded")

				ignoredAddr := net.JoinHostPort("localhost", strconv.Itoa(ignoredPort))
				gomega.Consistently(func() bool {
					conn, err := net.DialTimeout("tcp", ignoredAddr, time.Second)
					if err != nil {
						return false
					}
					_ = conn.Close()
					return true
				}, 5*time.Second, time.Second).Should(gomega.BeFalse())
			},
		)

		ginkgo.It(
			"retries an exact auto-forward when its occupied host port is released",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
			func(ctx context.Context) {
				framework.SkipOnWindows("skipping on windows")

				requirePort := 9503

				// Occupy the host port BEFORE starting the workspace
				hostListener, err := net.Listen(
					"tcp",
					net.JoinHostPort("localhost", strconv.Itoa(requirePort)),
				)
				framework.ExpectNoError(err)
				ginkgo.DeferCleanup(func() {
					_ = hostListener.Close()
				})

				tempDir := framework.CopyTestdata("tests/ssh/testdata/ports-attributes", initialDir)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAdd(ctx, "docker")
				err = f.DevsyProviderUse(ctx, "docker")
				framework.ExpectNoError(err)

				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				})

				err = f.DevsyUp(ctx, tempDir)
				framework.ExpectNoError(err)

				serverCtx, serverCancel := context.WithCancel(ctx)
				defer serverCancel()

				serverArgs := []string{
					cmdWorkspace,
					"exec",
					tempDir,
					"--",
					"go",
					"run",
					"server.go",
					strconv.Itoa(requirePort),
				}

				var wg sync.WaitGroup
				wg.Go(func() {
					_ = f.ExecCommandStdout(serverCtx, serverArgs)
				})
				ginkgo.DeferCleanup(func() {
					serverCancel()
					wg.Wait()
				})

				// #nosec G204 -- test command with controlled arguments
				tunnelCmd := exec.CommandContext(
					serverCtx,
					f.DevsyBinDir+"/"+f.DevsyBinName,
					"internal",
					"browser-tunnel",
					"--workspace",
					tempDir,
					"--forward-ports",
					"--user",
					"vscode",
				)
				output := gbytes.NewBuffer()
				tunnelCmd.Stdout, tunnelCmd.Stderr = output, output
				framework.ExpectNoError(tunnelCmd.Start())
				wg.Go(func() { _ = tunnelCmd.Wait() })

				gomega.Eventually(output, 60*time.Second, 100*time.Millisecond).
					Should(gbytes.Say("Port 9503 required but unavailable"))
				framework.ExpectNoError(hostListener.Close())
				expectPortRespondsPong(requirePort, "same service should respond after release")
			},
		)
	})
