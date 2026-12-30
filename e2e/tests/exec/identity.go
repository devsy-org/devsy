package exec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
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
	config := fmt.Sprintf(
		`{"image":"mcr.microsoft.com/devcontainers/base:ubuntu","remoteUser":%q}`, remoteUser,
	)
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(config), 0o600),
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
