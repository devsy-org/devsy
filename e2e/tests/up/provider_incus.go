package up

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	incusName   = "incus"
	incusAgent  = "agent"
	incusJSON   = "--result-format=json"
	incusStatus = "status"
	incusCat    = "cat"
	incusID     = "--id"
	incusProbe  = "release-probe"
)

var _ = ginkgo.Describe("Incus release lifecycle", ginkgo.Label("incus"), func() {
	ginkgo.It("keeps agent work across a stopped guest", func(ctx context.Context) {
		if runtime.GOOS != osLinux || os.Getenv("DEVSY_E2E_INCUS") != "1" {
			ginkgo.Skip("requires DEVSY_E2E_INCUS=1 on a disposable Linux Incus host")
		}
		mode := os.Getenv("DEVSY_E2E_INCUS_TYPE")
		if mode == "" {
			mode = "container"
		}
		gomega.Expect(mode).To(gomega.BeElementOf("container", "vm"))
		t := ginkgo.GinkgoT()
		t.Setenv(config.EnvHome, t.TempDir())
		t.Setenv(config.EnvConfig, "")
		t.Setenv("DEVSY_CONTEXT", "default")
		t.Setenv("DEVSY_PROVIDER", "")
		config.ResetPathManager()
		ginkgo.DeferCleanup(config.ResetPathManager)
		f := framework.NewDefaultFramework("bin")
		framework.ExpectNoError(f.DevsyProviderAdd(ctx, incusName, "--option=INCUS_TYPE="+mode))
		id := "incus-" + random.String(12)
		ginkgo.DeferCleanup(func(cleanup context.Context) error {
			bounded, cancel := framework.DetachedCleanupContext(cleanup, 5*time.Minute)
			defer cancel()
			return f.DevsyWorkspaceDelete(bounded, id)
		})
		folder := t.TempDir()
		content := `{"image":"mcr.microsoft.com/devcontainers/base:ubuntu-24.04",` +
			`"postCreateCommand":"echo prepared > /tmp/incus-ready","waitFor":"postCreateCommand"}`
		framework.ExpectNoError(
			os.WriteFile(filepath.Join(folder, ".devcontainer.json"), []byte(content), 0o600),
		)
		incusUp(ctx, f, id, folder)
		checkIncusHelper(ctx, f, id)
		incusRunAgent(ctx, f, id)
		framework.ExpectNoError(
			f.ExecCommandStdout(ctx, []string{cmdWorkspace, "stop", id, noStatusFlag}),
		)
		incusState(ctx, f, id, "Stopped")
		incusUp(ctx, f, id, id)
		out, err := f.ExecCommandOutput(
			ctx,
			[]string{
				cmdWorkspace,
				compatibilityExecCommand,
				id,
				noStatusFlag,
				"--",
				incusCat,
				"result.txt",
			},
		)
		framework.ExpectNoError(err)
		gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("prepared"))
		framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, id))
		_, stderr, err := f.ExecCommandCapture(
			ctx,
			[]string{cmdWorkspace, incusStatus, id, incusJSON, noStatusFlag},
		)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderr).To(gomega.ContainSubstring("workspace_not_found"))
	}, ginkgo.SpecTimeout(45*time.Minute))
})

func incusUp(ctx context.Context, f *framework.Framework, id, source string) {
	out, err := f.ExecCommandJSON(ctx, []string{
		cmdWorkspace, "up", source, incusID, id, "--provider=incus",
		"--ide=none", "--ssh-configure=false", "--disable-daemon", noStatusFlag, incusJSON,
	})
	framework.ExpectNoError(err)
	gomega.Expect(out["outcome"]).To(gomega.Equal("success"))
	incusState(ctx, f, id, "Running")
}

func incusState(ctx context.Context, f *framework.Framework, id, want string) {
	out, err := f.ExecCommandJSON(
		ctx,
		[]string{cmdWorkspace, incusStatus, id, incusJSON, noStatusFlag},
	)
	framework.ExpectNoError(err)
	gomega.Expect(out["state"]).To(gomega.Equal(want))
}

func checkIncusHelper(ctx context.Context, f *framework.Framework, id string) {
	if os.Getenv(config.EnvAgentURL) != "" || os.Getenv(config.EnvAgentBinary) != "" {
		return
	}
	const versionFlag = "--version"
	host, err := f.ExecCommandOutput(ctx, []string{versionFlag})
	framework.ExpectNoError(err)
	out, err := f.ExecCommandOutput(ctx, []string{
		cmdWorkspace, compatibilityExecCommand, id, noStatusFlag, "--",
		config.ContainerDevsyHelperLocation, versionFlag,
	})
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(strings.TrimSpace(host)))
}

func incusRunAgent(ctx context.Context, f *framework.Framework, id string) {
	framework.ExpectNoError(f.ExecCommandStdout(ctx, []string{
		cmdWorkspace,
		compatibilityExecCommand,
		id,
		noStatusFlag,
		"--",
		"sh",
		"-c",
		"git init -q && git add -A && git -c user.name=test -c user.email=test@example.com commit -qm base",
	}))
	framework.ExpectNoError(f.ExecCommandStdout(ctx, []string{
		incusAgent, "start", id, "--name", incusProbe,
		"--task=report setup", "--agent=probe=cat /tmp/incus-ready > result.txt", noStatusFlag,
	}))
	result, err := f.ExecCommandJSON(
		ctx,
		[]string{incusAgent, "wait", id, incusProbe, "--timeout=2m", incusJSON, noStatusFlag},
	)
	framework.ExpectNoError(err)
	gomega.Expect(result["status"]).To(gomega.Equal("done"))
	diff, err := f.ExecCommandOutput(
		ctx,
		[]string{incusAgent, "diff", id, incusProbe, "--result-format=plain", noStatusFlag},
	)
	framework.ExpectNoError(err)
	gomega.Expect(diff).To(gomega.ContainSubstring("+prepared"))
}
