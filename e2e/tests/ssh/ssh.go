package ssh

import (
	"context"
	"encoding/base64"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/logging/redact"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	osWindows = "windows"

	gpgTestKeyFingerprint = "07F681B9FD6C3411F679" + "BFD1F51769DB572DDD3F"

	envSSHAuthSock = "SSH_AUTH_SOCK"

	sshOptStrictHostKeyCheckingNo = "StrictHostKeyChecking=no"
	sshOptUserKnownHostsFileNull  = "UserKnownHostsFile=/dev/null"
	sshOptForwardAgentNo          = "ForwardAgent=no"

	gitCfgUserNameCmd   = "git config user.name 'Test User'"
	gitCfgUserEmailCmd  = "git config user.email 'test@example.com'"
	gitCfgCommitSignCmd = "git config commit.gpgsign true"
	gitAddFileCmd       = "git add file.txt"
	gitVerifyCommitCmd  = "git verify-commit HEAD 2>&1"
)

var _ = ginkgo.Describe(
	"GitHub CLI credential forwarding",
	ginkgo.Label(cmdSSH, "gh-forwarding"),
	func() {
		ginkgo.It(
			"should forward host GitHub CLI authentication without a container login",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			testGitHubCLIForwarding,
		)
		ginkgo.It("should prepare credentials before the first public workspace SSH command",
			ginkgo.SpecTimeout(framework.TimeoutLong()), testPublicGitHubCLIForwarding)
	},
)

var _ = ginkgo.Describe("devsy ssh test suite", ginkgo.Label("ssh"), ginkgo.Ordered, func() {
	var initialDir string

	ginkgo.BeforeEach(func() {
		var err error
		initialDir, err = os.Getwd()
		framework.ExpectNoError(err)
	})

	ginkgo.It(
		"should start a new workspace with a docker provider (default) and SSH into it",
		ginkgo.SpecTimeout(framework.TimeoutShort()),
		func(ctx context.Context) {
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")

			// Start up devsy workspace
			devsyUpDeadline := time.Now().Add(5 * time.Minute)
			devsyUpCtx, cancel := context.WithDeadline(ctx, devsyUpDeadline)
			defer cancel()
			err := f.DevsyUp(devsyUpCtx, tempDir)
			framework.ExpectNoError(err)

			devsySSHDeadline := time.Now().Add(20 * time.Second)
			devsySSHCtx, cancelSSH := context.WithDeadline(ctx, devsySSHDeadline)
			defer cancelSSH()
			err = f.DevsySSHEchoTestString(devsySSHCtx, tempDir)
			framework.ExpectNoError(err)
		},
	)

	ginkgo.It("reports only bound SSH listeners and their assigned ports",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), func(ctx ginkgo.SpecContext) {
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))
			forward := func(flag, source string) (string, error) {
				_, stderr, err := f.ExecCommandCapture(ctx, []string{
					cmdWorkspace, cmdSSH, tempDir, flag, source + ":127.0.0.1:3000",
					names.Flag(names.ForwardPortsTimeout), "500ms",
					names.Flag(names.LogLevel), "info", names.Flag(names.LogFormat), "plain",
				})
				return stderr, err
			}
			var config net.ListenConfig
			busy, err := config.Listen(ctx, "tcp", "127.0.0.1:0")
			framework.ExpectNoError(err)
			defer func() { _ = busy.Close() }()
			stderr, err := forward("-L", busy.Addr().String())
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).To(gomega.ContainSubstring(busy.Addr().String()))
			gomega.Expect(stderr).NotTo(gomega.ContainSubstring("Forwarding local"))

			const assigned = `tcp/127\.0\.0\.1:[1-9]\d*`
			stderr, err = forward("-L", "127.0.0.1:0")
			framework.ExpectNoError(err)
			gomega.Expect(stderr).
				To(gomega.MatchRegexp(`Forwarding local ` + assigned + ` to remote tcp/127\.0\.0\.1:3000`))
			stderr, err = forward("-R", "127.0.0.1:0")
			framework.ExpectNoError(err)
			gomega.Expect(stderr).
				To(gomega.MatchRegexp(`Reverse forwarding remote ` + assigned + ` to local tcp/127\.0\.0\.1:3000`))
		})

	ginkgo.It("preserves SSH query strings and rejects conflicting commands before startup",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), func(ctx ginkgo.SpecContext) {
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))
			const query = "https://example.test/items?a=one&b=two"
			out, _, err := f.ExecCommandCapture(ctx, []string{
				cmdWorkspace, cmdSSH, tempDir, names.Flag(names.SetEnv), "API_URL=" + query,
				names.Flag(names.Command), "printenv API_URL",
			})
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(query))
			framework.ExpectNoError(f.DevsyStop(ctx, tempDir))
			for _, flag := range []string{"-L", "-R"} {
				_, stderr, err := f.ExecCommandCapture(ctx, []string{
					cmdWorkspace, cmdSSH, tempDir, flag, "127.0.0.1:3101:127.0.0.1:3000",
					names.Flag(names.Command), "pwd",
				})
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(stderr).To(gomega.ContainSubstring("separate SSH sessions"))
			}
			state, err := f.DevsyStatus(ctx, tempDir)
			framework.ExpectNoError(err)
			gomega.Expect(state.State).To(gomega.BeEquivalentTo(client.StatusStopped))
		})

	ginkgo.It(
		"should not copy host environment variables into the container",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			ginkgo.GinkgoT().Setenv("DEVSY_E2E_HOST_ONLY", "host-only-marker")
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

			out, err := f.DevsySSH(ctx, tempDir, "cat /var/run/devsy/result.json")
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.ContainSubstring("SubstitutionContext"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("host-only-marker"))
		},
	)

	ginkgo.It(
		"should not start a stopped workspace when asked not to",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))
			framework.ExpectNoError(f.DevsyStop(ctx, tempDir))

			_, stderr, err := f.ExecCommandCapture(ctx, []string{
				cmdWorkspace, cmdSSH, names.Flag(names.NoStart),
				names.Flag(names.Command), "exit 0", tempDir,
			})
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).To(gomega.ContainSubstring("workspace_not_running"))

			status, err := f.DevsyStatus(ctx, tempDir)
			framework.ExpectNoError(err)
			gomega.Expect(status.State).To(gomega.BeEquivalentTo(client.StatusStopped))
		},
	)

	ginkgo.It(
		"should start workspace with GPG forwarding when host uses SSH signing format",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/gpg-forwarding")

			sshKeyDir := ginkgo.GinkgoT().TempDir()

			keyPath := filepath.Join(sshKeyDir, "id_ed25519")
			// #nosec G204 -- test command with controlled arguments
			err := exec.Command(
				"ssh-keygen", "-t", "ed25519", "-f", keyPath, "-N", "", "-q",
			).Run()
			framework.ExpectNoError(err)

			gitConfigDir := ginkgo.GinkgoT().TempDir()
			gitConfigPath := filepath.Join(gitConfigDir, ".gitconfig")
			gitConfigContent := "[gpg]\n\tformat = ssh\n[user]\n\tsigningKey = " +
				keyPath + ".pub\n\tname = Test\n\temail = test@test.com\n"
			err = os.WriteFile(gitConfigPath, []byte(gitConfigContent), 0o600)
			framework.ExpectNoError(err)
			ginkgo.GinkgoT().Setenv("GIT_CONFIG_GLOBAL", gitConfigPath)

			err = f.DevsyUp(ctx, tempDir, names.Flag(names.SSHGPGForwarding))
			framework.ExpectNoError(err)

			devsySSHDeadline := time.Now().Add(20 * time.Second)
			devsySSHCtx, cancelSSH := context.WithDeadline(ctx, devsySSHDeadline)
			defer cancelSSH()
			err = f.DevsySSHEchoTestString(devsySSHCtx, tempDir)
			framework.ExpectNoError(err)
		},
	)

	ginkgo.It(
		"should expose the host GPG secret key in the container via agent forwarding",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/gpg-forwarding")

			ginkgo.GinkgoT().Setenv("GNUPGHOME", ginkgo.GinkgoT().TempDir())
			framework.ExpectNoError(
				framework.ImportGpgKey(filepath.Join(tempDir, "gpg-private.key")),
			)

			err := f.DevsyUp(ctx, tempDir, names.Flag(names.SSHGPGForwarding))
			framework.ExpectNoError(err)

			sshCtx, cancelSSH := context.WithDeadline(ctx, time.Now().Add(30*time.Second))
			defer cancelSSH()
			err = f.DevsySSHGpgSecretKeyForwarded(sshCtx, tempDir, gpgTestKeyFingerprint)
			framework.ExpectNoError(err)
		},
	)

	ginkgo.It(
		"should set up git SSH signature helper and sign a commit",
		ginkgo.SpecTimeout(framework.TimeoutLong()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/ssh-signing")

			// Generate a temporary SSH key for signing
			sshKeyDir, err := os.MkdirTemp("", "devsy-ssh-signing-test")
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(func() { _ = os.RemoveAll(sshKeyDir) })

			keyPath := filepath.Join(sshKeyDir, "id_ed25519")
			// #nosec G204 -- test command with controlled arguments
			err = exec.Command(
				"ssh-keygen", "-t", "ed25519", "-f", keyPath, "-N", "", "-q",
			).Run()
			framework.ExpectNoError(err)

			agentOut, err := exec.Command("ssh-agent", "-s").Output()
			framework.ExpectNoError(err)
			t := ginkgo.GinkgoT()
			var agentPID string
			for line := range strings.SplitSeq(string(agentOut), "\n") {
				for _, prefix := range []string{"SSH_AUTH_SOCK=", "SSH_AGENT_PID="} {
					if _, after, ok := strings.Cut(line, prefix); ok {
						val := after
						if semi := strings.Index(val, ";"); semi >= 0 {
							val = val[:semi]
						}
						key := prefix[:len(prefix)-1]
						if key == "SSH_AGENT_PID" {
							agentPID = val
						}
						t.Setenv(key, val)
					}
				}
			}
			ginkgo.DeferCleanup(func(_ context.Context) {
				if agentPID != "" {
					// #nosec G204 -- controlled pid from ssh-agent we started
					_ = exec.Command("kill", agentPID).Run()
				}
			})

			// #nosec G204 -- test command with controlled arguments
			err = exec.Command("ssh-add", keyPath).Run()
			framework.ExpectNoError(err)

			// Start workspace with git-ssh-signing-key flag
			err = f.DevsyUp(ctx, tempDir, "--git-ssh-signing-key", keyPath+".pub")
			framework.ExpectNoError(err)

			// Verify helper installation, git config, and a signed commit
			// in a single SSH session with --start-services so the
			// credentials server tunnel is active. The helper is installed
			// asynchronously by the credentials server, so retry briefly.
			commitCmd := strings.Join([]string{
				"for i in $(seq 1 30); do test -x /usr/local/bin/devsy-ssh-signature && break; sleep 1; done",
				"test -x /usr/local/bin/devsy-ssh-signature",
				"test \"$(git config --global gpg.ssh.program)\" = devsy-ssh-signature",
				"test \"$(git config --global gpg.format)\" = ssh",
				"cd /tmp",
				"git init test-sign-repo",
				"cd test-sign-repo",
				gitCfgUserNameCmd,
				gitCfgUserEmailCmd,
				gitCfgCommitSignCmd,
				"echo test > testfile",
				"git add testfile",
				"git commit -m 'signed test commit' 2>&1",
				"ssh-add -L | head -1 > /tmp/test_signing_key.pub",
				"git config --global user.signingkey /tmp/test_signing_key.pub",
				"echo world >> file.txt",
				gitAddFileCmd,
				"git commit -m 'signed commit with file path key' 2>&1",
			}, " && ")

			// The signing key must be passed on each SSH invocation so the
			// credentials server can configure the helper inside the container.
			sshBase := []string{
				cmdWorkspace,
				cmdSSH,
				"--agent-forwarding",
				"--start-services",
				"--git-ssh-signing-key", keyPath + ".pub",
				tempDir,
			}

			stdout, stderr, err := f.ExecCommandDiagnosticCapture(ctx,
				append(sshBase, flagCommand, commitCmd),
			)
			reportSSHCommandOutput("commit", stdout, stderr)
			framework.ExpectNoError(err)

			expectSSHSubstring(stdout, "signed test commit",
				"git commit should succeed with the signed test commit message",
				true,
			)

			// Verify the commit is signed with a valid SSH signature.
			pubKeyBytes, err := os.ReadFile(
				keyPath + ".pub",
			) // #nosec G304 -- test file with controlled path
			framework.ExpectNoError(err)
			pubKey := strings.TrimSpace(string(pubKeyBytes))

			otherKeyPath := filepath.Join(sshKeyDir, "other_ed25519")
			// #nosec G204 -- test command with controlled arguments
			err = exec.Command(
				"ssh-keygen", "-t", "ed25519", "-f", otherKeyPath, "-N", "", "-q",
			).Run()
			framework.ExpectNoError(err)
			// #nosec G204 -- test command with controlled arguments
			err = exec.Command("ssh-add", otherKeyPath).Run()
			framework.ExpectNoError(err)
			otherPubKey, err := os.ReadFile(
				otherKeyPath + ".pub",
			) // #nosec G304 -- test file with controlled path
			framework.ExpectNoError(err)

			refusedCmd := strings.Join([]string{
				"for i in $(seq 1 30); do test -x /usr/local/bin/devsy-ssh-signature && break; sleep 1; done",
				"cd /tmp/test-sign-repo",
				"echo '" + strings.TrimSpace(string(otherPubKey)) + "' > /tmp/other_key.pub",
				"! git -c user.signingkey=/tmp/other_key.pub commit --allow-empty -m 'other key' 2>&1",
			}, " && ")
			stdout, stderr, err = f.ExecCommandDiagnosticCapture(ctx,
				append(sshBase, flagCommand, refusedCmd),
			)
			reportSSHCommandOutput("refused", stdout, stderr)
			framework.ExpectNoError(err)

			verifyCmd := strings.Join([]string{
				"cd /tmp/test-sign-repo",
				"echo 'test@example.com " + pubKey + "' > /tmp/allowed_signers",
				"git config gpg.ssh.allowedSignersFile /tmp/allowed_signers",
				gitVerifyCommitCmd,
			}, " && ")

			stdout, stderr, err = f.ExecCommandDiagnosticCapture(ctx,
				append(sshBase, flagCommand, verifyCmd),
			)
			reportSSHCommandOutput("verify", stdout, stderr)
			framework.ExpectNoError(err)

			// git verify-commit writes signature details to stderr
			combined := stdout + stderr
			expectSSHSubstring(combined, "Good",
				"git verify-commit should report a good SSH signature",
				true,
			)

			// And confirm the signature log shows the correct principal
			logCmd := "cd /tmp/test-sign-repo && git log --show-signature -1 2>&1"
			stdout, stderr, err = f.ExecCommandDiagnosticCapture(ctx,
				append(sshBase, flagCommand, logCmd),
			)
			reportSSHCommandOutput("log", stdout, stderr)
			framework.ExpectNoError(err)

			combined = stdout + stderr
			expectSSHSubstring(combined, "Good",
				"git log --show-signature should report a good signature",
				true,
			)
			expectSSHSubstring(combined, "test@example.com",
				"signature should be associated with the test email principal",
				true,
			)
		},
	)

	ginkgo.It(
		"should not install git SSH signature helper when signing key is not provided",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/ssh-signing")

			// Start workspace WITHOUT --git-ssh-signing-key
			err := f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			// Verify the helper script was NOT installed
			out, err := f.DevsySSH(ctx, tempDir,
				"test -x /usr/local/bin/devsy-ssh-signature && echo EXISTS || echo MISSING",
			)
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(out)).To(
				gomega.Equal("MISSING"),
				"devsy-ssh-signature helper should not be installed without --git-ssh-signing-key",
			)

			// Verify git config was NOT set for SSH signing
			out, err = f.DevsySSH(ctx, tempDir,
				"git config --global gpg.ssh.program || echo UNSET",
			)
			framework.ExpectNoError(err)
			gomega.Expect(strings.TrimSpace(out)).To(
				gomega.Equal("UNSET"),
				"gpg.ssh.program should not be configured without --git-ssh-signing-key",
			)
		},
	)

	ginkgo.It(
		"should surface clear error when SSH signing fails",
		ginkgo.SpecTimeout(framework.TimeoutLong()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/ssh-signing")

			// Generate a key but do NOT add it to the ssh-agent so signing will fail
			sshKeyDir, err := os.MkdirTemp("", "devsy-ssh-signing-err-test")
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(func() { _ = os.RemoveAll(sshKeyDir) })

			keyPath := filepath.Join(sshKeyDir, "id_ed25519")
			// #nosec G204 -- test command with controlled arguments
			err = exec.Command(
				"ssh-keygen", "-t", "ed25519", "-f", keyPath, "-N", "", "-q",
			).Run()
			framework.ExpectNoError(err)

			// Start workspace with signing key
			err = f.DevsyUp(ctx, tempDir, "--git-ssh-signing-key", keyPath+".pub")
			framework.ExpectNoError(err)

			// Attempt a signed commit - this should fail because the key
			// is not in the agent, but the error must be human-readable.
			commitCmd := strings.Join([]string{
				"cd /tmp",
				"git init test-sign-err-repo",
				"cd test-sign-err-repo",
				gitCfgUserNameCmd,
				gitCfgUserEmailCmd,
				gitCfgCommitSignCmd,
				"echo test > testfile",
				"git add testfile",
				"git commit -m 'signed test commit' 2>&1",
			}, " && ")

			stdout, stderr, err := f.ExecCommandDiagnosticCapture(ctx, []string{
				cmdWorkspace,
				cmdSSH,
				"--agent-forwarding",
				"--start-services",
				tempDir,
				flagCommand, commitCmd,
			})
			reportSSHCommandOutput("error commit", stdout, stderr)

			// The commit should fail
			combined := stdout + stderr
			if err != nil {
				combined += err.Error()
			}

			// The error must NOT contain JSON decode artifacts
			expectSSHSubstring(
				combined,
				"invalid character",
				"error should not contain JSON parse errors - error messages must be human-readable",
				false,
			)
		},
	)

	ginkgo.It(
		"should sign commits via default relay using a tilde private key without ssh-agent",
		ginkgo.SpecTimeout(framework.TimeoutLong()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			privKeyBase64, pubKey := setupIsolatedTildeSigningHome()

			tempDir, err := framework.CopyToTempDir("tests/ssh/testdata/ssh-signing")
			framework.ExpectNoError(err)

			f := framework.NewDefaultFramework(filepath.Join(initialDir, "bin"))
			_ = f.DevsyProviderAdd(ctx, "docker")
			err = f.DevsyProviderUse(ctx, "docker")
			framework.ExpectNoError(err)

			ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
				_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				framework.CleanupTempDir(initialDir, tempDir)
			})

			err = f.DevsyUp(ctx, tempDir)
			framework.ExpectNoError(err)

			signCmd := buildTildeSigningScript(privKeyBase64, pubKey)
			stdout, stderr, err := f.ExecCommandDiagnosticCapture(ctx, []string{
				cmdWorkspace,
				cmdSSH,
				names.Flag(names.StartServices),
				tempDir,
				names.Flag(names.Command),
				signCmd,
			})
			reportSSHCommandOutput("tilde signing", stdout, stderr)
			framework.ExpectNoError(err)

			const goodSig = `Good "git" signature`
			combined := stdout + stderr
			expectSSHSubstring(combined, "signed via default tilde relay",
				"commit signed via host-forwarded tilde key should succeed",
				true,
			)
			expectSSHSubstring(combined, "signed via workspace tilde override",
				"commit signed via workspace repo-local tilde private key should succeed",
				true,
			)
			expectSSHSubstring(combined, goodSig,
				"git verify-commit should report a valid SSH signature",
				true,
			)
			gomega.Expect(strings.Count(combined, goodSig)).To(
				gomega.Equal(2),
				"both signed commits should verify with Good \"git\" signature",
			)
			gomega.Expect(filepath.Join(os.Getenv("HOME"), "signer.used")).To(
				gomega.BeAnExistingFile(), "the host's gpg.ssh.program should sign the commits",
			)
		},
	)

	ginkgo.It(
		"should sign commits as root in an image without sudo",
		ginkgo.SpecTimeout(framework.TimeoutLong()),
		func(ctx ginkgo.SpecContext) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			privKeyBase64, pubKey := setupIsolatedTildeSigningHome()
			f, tempDir := setupSSHWorkspace(
				ctx, initialDir, "tests/ssh/testdata/ssh-signing-no-sudo",
			)
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

			stdout, stderr, err := f.ExecCommandDiagnosticCapture(ctx, []string{
				cmdWorkspace,
				cmdSSH,
				names.Flag(names.StartServices),
				tempDir,
				names.Flag(names.Command),
				"! command -v sudo && " + buildTildeSigningScript(privKeyBase64, pubKey),
			})
			reportSSHCommandOutput("signing without sudo", stdout, stderr)
			framework.ExpectNoError(err)
		},
	)

	ginkgo.It(
		"should start a new workspace with a docker provider (default) and forward a port into it",
		ginkgo.SpecTimeout(framework.TimeoutShort()),
		func(ctx context.Context) {
			if runtime.GOOS == osWindows {
				ginkgo.Skip("skipping on windows")
			}

			tempDir, err := framework.CopyToTempDir("tests/ssh/testdata/forward-test")
			framework.ExpectNoError(err)

			f := framework.NewDefaultFramework(initialDir + "/bin")
			_ = f.DevsyProviderAdd(ctx, "docker")
			err = f.DevsyProviderUse(ctx, "docker")
			framework.ExpectNoError(err)

			ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
				err = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
				framework.ExpectNoError(err)
				framework.CleanupTempDir(initialDir, tempDir)
			})

			source := rand.NewSource(time.Now().UnixNano())
			rng := rand.New(source) // #nosec G404 -- weak random is fine for test port selection
			port := rng.Intn(1000) + 50000

			devsyUpCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			err = f.DevsyUp(devsyUpCtx, tempDir)
			framework.ExpectNoError(err)

			ginkgo.GinkgoWriter.Println("Starting pong service on port", port)
			// Create a cancelable context for the server command
			serverCtx, serverCancel := context.WithCancel(ctx)
			defer serverCancel()
			// #nosec G204 -- test command with controlled arguments
			serverCmd := exec.CommandContext(serverCtx, f.DevsyBinDir+"/"+f.DevsyBinName,
				cmdWorkspace, cmdSSH, tempDir, flagCommand,
				"go run /workspaces/"+filepath.Base(tempDir)+"/server.go "+strconv.Itoa(port),
			)
			err = serverCmd.Start()
			framework.ExpectNoError(err)
			var wg sync.WaitGroup
			wg.Go(func() {
				_ = serverCmd.Wait()
			})

			portForwardCtx, cancelPort := context.WithTimeout(
				ctx,
				60*time.Second,
			)
			defer cancelPort()

			ginkgo.GinkgoWriter.Println("Starting port forwarding for port", port)
			wg.Go(func() {
				_ = f.DevsyPortTest(portForwardCtx, strconv.Itoa(port), tempDir)
			})
			ginkgo.DeferCleanup(func() {
				serverCancel()
				cancelPort()
				wg.Wait()
			})

			ginkgo.GinkgoWriter.Println("Polling for port", port, "to be accessible")
			address := net.JoinHostPort("localhost", strconv.Itoa(port))

			var out string
			gomega.Eventually(func() string {
				conn, err := net.DialTimeout("tcp", address, 3*time.Second)
				if err == nil {
					_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
					buf := make([]byte, 1024)
					n, readErr := conn.Read(buf)
					_ = conn.Close()
					if readErr == nil && n > 0 {
						out = string(buf[:n])
						return out
					}
				}
				return ""
			}, 60*time.Second, 2*time.Second).Should(
				gomega.Equal("PONG\n"),
				"Port forwarding failed to establish connection",
			)
			ginkgo.GinkgoWriter.Println("Port forwarding test successful")
		},
	)
})

func setupSSHWorkspace(
	ctx context.Context,
	initialDir, fixture string,
) (f *framework.Framework, tempDir string) {
	ginkgo.GinkgoHelper()

	tempDir, err := framework.CopyToTempDir(fixture)
	framework.ExpectNoError(err)

	f = framework.NewDefaultFramework(initialDir + "/bin")
	_ = f.DevsyProviderAdd(ctx, "docker")
	err = f.DevsyProviderUse(ctx, "docker")
	framework.ExpectNoError(err)

	ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
		_ = f.DevsyWorkspaceDelete(cleanupCtx, tempDir)
		framework.CleanupTempDir(initialDir, tempDir)
	})

	return f, tempDir
}

func setupIsolatedTildeSigningHome() (origHome, hostHome string) {
	t := ginkgo.GinkgoT()
	origHome, err := os.UserHomeDir()
	framework.ExpectNoError(err)
	if os.Getenv("DOCKER_CONFIG") == "" && origHome != "" {
		t.Setenv("DOCKER_CONFIG", filepath.Join(origHome, ".docker"))
	}

	hostHome = t.TempDir()
	t.Setenv("HOME", hostHome)
	t.Setenv("DEVSY_HOME", filepath.Join(hostHome, ".devsy"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(hostHome, ".gitconfig"))
	t.Setenv(envSSHAuthSock, "")

	return writeTildeSigningKeyAndGitConfig(hostHome)
}

func writeTildeSigningKeyAndGitConfig(hostHome string) (keyPath, configPath string) {
	sshDir := filepath.Join(hostHome, ".ssh")
	framework.ExpectNoError(os.MkdirAll(sshDir, 0o700))

	keyPath = filepath.Join(sshDir, "git_signing_ed25519")
	// #nosec G204 -- test command with controlled arguments
	err := exec.Command(
		"ssh-keygen", "-t", "ed25519", "-f", keyPath, "-N", "", "-q",
	).Run()
	framework.ExpectNoError(err)

	signer := filepath.Join(hostHome, "signer")
	// #nosec G306 -- the signing program has to be executable
	err = os.WriteFile(
		signer,
		[]byte("#!/bin/sh\ntouch \"$0.used\"\nexec ssh-keygen \"$@\"\n"),
		0o700,
	)
	framework.ExpectNoError(err)

	gitConfig := "[user]\n" +
		"\tsigningkey = ~/.ssh/git_signing_ed25519\n" +
		"[gpg]\n" +
		"\tformat = ssh\n" +
		"[gpg \"ssh\"]\n" +
		"\tprogram = " + signer + "\n" +
		"[commit]\n" +
		"\tgpgsign = true\n"
	err = os.WriteFile(filepath.Join(hostHome, ".gitconfig"), []byte(gitConfig), 0o600)
	framework.ExpectNoError(err)

	// #nosec G304 -- test file with controlled path
	privKeyBytes, err := os.ReadFile(keyPath)
	framework.ExpectNoError(err)

	// #nosec G304 -- test file with controlled path
	pubKeyBytes, err := os.ReadFile(keyPath + ".pub")
	framework.ExpectNoError(err)

	return base64.StdEncoding.EncodeToString(privKeyBytes),
		strings.TrimSpace(string(pubKeyBytes))
}

func buildTildeSigningScript(privKeyBase64, pubKey string) string {
	allowedSignersBase64 := base64.StdEncoding.EncodeToString(
		[]byte("test@example.com " + pubKey + "\n"),
	)
	waitForHelperCmd := "for i in $(seq 1 30); do " +
		"test -x /usr/local/bin/devsy-ssh-signature && " +
		"test \"$(git config --global gpg.ssh.program)\" = devsy-ssh-signature && " +
		"break; sleep 1; done"

	return strings.Join([]string{
		"mkdir -p ~/.ssh",
		"chmod 700 ~/.ssh",
		"printf '%s' '" + privKeyBase64 + "' | base64 -d > ~/.ssh/git_signing_ed25519",
		"chmod 600 ~/.ssh/git_signing_ed25519",
		waitForHelperCmd,
		"test -x /usr/local/bin/devsy-ssh-signature",
		"test \"$(git config --global gpg.ssh.program)\" = devsy-ssh-signature",
		"test \"$(git config --global gpg.format)\" = ssh",
		"rm -rf /tmp/test-tilde-sign-repo",
		"git init /tmp/test-tilde-sign-repo",
		"cd /tmp/test-tilde-sign-repo",
		gitCfgUserNameCmd,
		gitCfgUserEmailCmd,
		gitCfgCommitSignCmd,
		"printf '%s' '" + allowedSignersBase64 + "' | base64 -d > /tmp/tilde_allowed_signers",
		"git config gpg.ssh.allowedSignersFile /tmp/tilde_allowed_signers",
		"echo first > file.txt",
		gitAddFileCmd,
		"git commit -m 'signed via default tilde relay' 2>&1",
		gitVerifyCommitCmd,
		"git config user.signingkey '~/.ssh/git_signing_ed25519'",
		"echo second >> file.txt",
		gitAddFileCmd,
		"git commit -m 'signed via workspace tilde override' 2>&1",
		gitVerifyCommitCmd,
		"ssh-keygen -q -t ed25519 -N '' -f ~/.ssh/workspace_only_ed25519",
		"git config user.signingkey '~/.ssh/workspace_only_ed25519'",
		"echo third >> file.txt",
		gitAddFileCmd,
		"! git commit -m 'workspace-only key must not sign' 2>&1",
		"test \"$(git rev-list --count HEAD)\" = 2",
	}, " && ")
}

func reportSSHCommandOutput(label, stdout, stderr string) {
	redactor := redact.New(redact.Options{Environment: os.Environ()})
	ginkgo.GinkgoWriter.Printf("%s stdout: %s\n", label, framework.ReportText(redactor, stdout))
	ginkgo.GinkgoWriter.Printf("%s stderr: %s\n", label, framework.ReportText(redactor, stderr))
}

func sshDiagnostic(value string) string {
	redactor := redact.New(redact.Options{Environment: os.Environ()})
	return framework.ReportText(redactor, value)
}

func expectSSHSubstring(output, fragment, description string, present bool) {
	gomega.Expect(strings.Contains(output, fragment)).To(
		gomega.Equal(present), "%s\nOutput: %s", description, sshDiagnostic(output),
	)
}
