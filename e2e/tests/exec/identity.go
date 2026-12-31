package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type execIdentityCase struct {
	user     string
	override bool
}

var _ = ginkgo.DescribeTable(
	"runs commands as the selected workspace user",
	ginkgo.Label("exec"),
	func(ctx context.Context, providerName string) {
		if providerName == "incus" && os.Getenv("DEVSY_E2E_INCUS") != "1" {
			ginkgo.Skip("set DEVSY_E2E_INCUS=1 on a host with Incus")
		}
		cwd, err := os.Getwd()
		framework.ExpectNoError(err)
		f := framework.NewDefaultFramework(filepath.Join(cwd, "bin"))
		framework.ExpectNoError(f.DevsyProviderAdd(ctx, providerName))
		workspace := upExecIdentityWorkspace(ctx, f, providerName, "vscode")
		assertExecIdentity(ctx, f, workspace, execIdentityCase{user: "vscode"})
		assertExecIdentity(ctx, f, workspace, execIdentityCase{user: "root", override: true})

		rootWorkspace := upExecIdentityWorkspace(ctx, f, providerName, "root")
		assertExecIdentity(ctx, f, rootWorkspace, execIdentityCase{user: "root"})
	},
	ginkgo.Entry("on Docker", "docker", ginkgo.SpecTimeout(framework.TimeoutLong())),
	ginkgo.Entry(
		"on Incus",
		"incus",
		ginkgo.Label("incus"),
		ginkgo.SpecTimeout(framework.TimeoutLong()),
	),
)

func upExecIdentityWorkspace(
	ctx context.Context,
	f *framework.Framework,
	providerName, remoteUser string,
) string {
	dir, err := os.MkdirTemp("", "devsy-exec-")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(os.RemoveAll, dir)
	id := filepath.Base(dir)
	contents := fmt.Sprintf(
		`{"image":"mcr.microsoft.com/devcontainers/base:ubuntu","remoteUser":%q}`, remoteUser,
	)
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(contents), 0o600),
	)
	ginkgo.DeferCleanup(f.CleanupWorkspace, id)
	framework.ExpectNoError(f.DevsyUp(ctx, dir, "--id", id, "--provider", providerName))
	return id
}

func assertExecIdentity(
	ctx context.Context,
	f *framework.Framework,
	workspace string,
	testCase execIdentityCase,
) {
	args := []string{cmdWorkspace, execCommand, workspace}
	if testCase.override {
		args = append(args, "--user", testCase.user)
	}
	stdout, stderr, err := f.ExecCommandCapture(ctx, append(args, "--", "id", "-un"))
	framework.ExpectNoError(err, stderr)
	gomega.Expect(strings.TrimSpace(stdout)).To(gomega.Equal(testCase.user))
	gomega.Expect(stderr).NotTo(gomega.ContainSubstring("Failed to probe user env"))
}

const (
	remoteDockerExecName    = "remote-docker-exec"
	remoteDockerExecTimeout = 15 * time.Second
)

var _ = ginkgo.DescribeTable(
	"checks the remote Docker container again when opening workspace exec",
	ginkgo.Label("exec"),
	func(ctx context.Context, state string, expectedLookups string) {
		requireRemoteDockerExecIsolation()
		account, err := user.Current()
		framework.ExpectNoError(err)
		fixtureDir := ginkgo.GinkgoT().TempDir()
		f := setUpRemoteDockerExec(fixtureDir, state)
		stdout, stderr, err := f.ExecCommandCapture(ctx, []string{
			cmdWorkspace, execCommand, remoteDockerExecName, "--provider", remoteDockerExecName,
			"--user", account.Username, "--user-env-probe", "none",
			"--", "sh", "-c", "printf 'guest ran'; exit 17",
		})
		root, openErr := os.OpenRoot(fixtureDir)
		framework.ExpectNoError(openErr)
		defer func() { framework.ExpectNoError(root.Close()) }()
		trace, readErr := root.ReadFile("docker-calls")
		framework.ExpectNoError(readErr, stderr)
		exit, ok := errors.AsType[*osexec.ExitError](err)
		gomega.Expect(ok).To(gomega.BeTrue(), "expected an exit status: %v\n%s", err, stderr)
		if state == "running" {
			gomega.Expect(string(trace)).To(gomega.HavePrefix(expectedLookups))
			gomega.Expect(exit.ExitCode()).To(gomega.Equal(17), stderr)
			gomega.Expect(stdout).To(gomega.Equal("guest ran"))
			return
		}
		gomega.Expect(string(trace)).To(gomega.Equal(expectedLookups), stderr)
		gomega.Expect(exit.ExitCode()).To(gomega.Equal(69), stderr)
		gomega.Expect(stderr).To(gomega.ContainSubstring("workspace is not running"))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	},
	ginkgo.Entry("container stops", ginkgo.SpecTimeout(remoteDockerExecTimeout),
		"exited", "ps\ninspect\nps\ninspect\n"),
	ginkgo.Entry("container disappears", ginkgo.SpecTimeout(remoteDockerExecTimeout),
		"missing", "ps\ninspect\nps\n"),
	ginkgo.Entry(
		"container stops before helper injection",
		ginkgo.SpecTimeout(remoteDockerExecTimeout),
		"before-injection",
		"ps\ninspect\nps\ninspect\nps\ninspect\n",
	),
	ginkgo.Entry(
		"container stops before server dispatch",
		ginkgo.SpecTimeout(remoteDockerExecTimeout),
		"after-injection",
		"ps\ninspect\nps\ninspect\nps\ninspect\nexec\nps\ninspect\n",
	),
	ginkgo.Entry(
		"container disappears before server dispatch",
		ginkgo.SpecTimeout(remoteDockerExecTimeout),
		"gone-after-injection",
		"ps\ninspect\nps\ninspect\nps\ninspect\nexec\nps\n",
	),
	ginkgo.Entry("container stays running", ginkgo.SpecTimeout(remoteDockerExecTimeout),
		"running", "ps\ninspect\nps\ninspect\n"),
)

func requireRemoteDockerExecIsolation() {
	ginkgo.GinkgoHelper()
	if runtime.GOOS != "linux" {
		ginkgo.Skip("uses a Linux Docker CLI fixture")
	}
	for _, path := range []string{devcconfig.SecretsEnvDir, devcconfig.LimitEnvFile} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			ginkgo.Skip("requires a host without mounted workspace environment files")
		}
	}
}

func setUpRemoteDockerExec(dir, state string) *framework.Framework {
	wd, err := os.Getwd()
	framework.ExpectNoError(err)
	f := framework.NewDefaultFramework(filepath.Join(wd, "bin"))
	binary := filepath.Join(f.DevsyBinDir, f.DevsyBinName)
	ginkgo.GinkgoT().Setenv("HOME", dir)
	ginkgo.GinkgoT().Setenv("TMPDIR", dir)
	ginkgo.GinkgoT().Setenv(config.EnvHome, filepath.Join(dir, "client"))
	ginkgo.GinkgoT().Setenv(config.EnvAgentPreferDownload, "false")
	ginkgo.GinkgoT().Setenv(config.EnvWorkspaceAgentBinary, binary)
	config.ResetPathManager()
	ginkgo.DeferCleanup(config.ResetPathManager)
	framework.ExpectNoError(os.Symlink(binary, filepath.Join(dir, config.BinaryName)))

	pc := &provider.ProviderConfig{Name: remoteDockerExecName}
	pc.Agent.Local = config.BoolFalse
	pc.Agent.Driver = provider.DockerDriver
	pc.Agent.Path = binary
	pc.Agent.DataPath = filepath.Join(dir, "remote")
	pc.Agent.Docker.Path = filepath.Join(wd, "tests", "exec", "testdata", "remote-docker.sh")
	pc.Agent.Docker.Env = map[string]string{"FIXTURE_DIR": dir, "NEXT_STATE": state}
	pc.Exec.Command = []string{"sh", "-c", `exec sh -c "$COMMAND"`}
	framework.ExpectNoError(provider.SaveProviderConfig(config.DefaultContext, pc))
	saveRemoteDockerExecWorkspace(dir)
	return f
}

func saveRemoteDockerExecWorkspace(dir string) {
	ws := &provider.Workspace{
		ID:       remoteDockerExecName,
		UID:      encoding.CreateNewUIDShort(remoteDockerExecName),
		Context:  config.DefaultContext,
		Provider: provider.WorkspaceProviderConfig{Name: remoteDockerExecName},
	}
	framework.ExpectNoError(provider.SaveWorkspaceConfig(ws))
	framework.ExpectNoError(provider.SaveWorkspaceResult(ws, &devcconfig.Result{
		ContainerDetails: &devcconfig.ContainerDetails{ID: "remote-fixture"},
		SubstitutionContext: &devcconfig.SubstitutionContext{
			ContainerWorkspaceFolder: dir,
		},
	}))
}
