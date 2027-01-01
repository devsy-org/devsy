package toolcontract

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const detachRunVerb = "run"

const detachPoolFile = `apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata:
  name: jobs
spec:
  source:
    repo: https://github.com/example/repo
  provider:
    name: docker
  capacity:
    maxConcurrent: 1
  agents:
    test:
      command: ["true"]
`

var _ = ginkgo.Describe("detached pool jobs", ginkgo.Label("tool-contract"), func() {
	ginkgo.BeforeEach(func() {
		if runtime.GOOS != "linux" {
			ginkgo.Skip("pools are Linux only")
		}
	})

	ginkgo.It("returns the session once the pool accepts it", func(ctx context.Context) {
		command, requests := detachCommand(
			ctx,
			[]string{
				detachRunVerb,
				sessionPoolName,
				"--agent",
				"test",
				"--detach",
				"--request-id",
				"build-42",
			},
			`{"type":"accepted","session":"`+waitSession+`","request_id":"build-42"}`,
		)
		out, err := command.Output()
		framework.ExpectNoError(err)
		gomega.Expect(out).To(gomega.MatchJSON(
			`{"session":"` + waitSession + `","request_id":"build-42"}`))
		gomega.Expect(<-requests).To(gomega.ContainSubstring(`"detach":true`))
	}, ginkgo.SpecTimeout(20*time.Second))

	ginkgo.It("exits with the job's code after its output", func(ctx context.Context) {
		command, requests := detachCommand(ctx, []string{"logs", sessionPoolName, waitSession},
			`{"type":"stdout","data":"ZG9uZQo="}`+"\n"+`{"type":"exit","code":7}`)
		out, err := command.Output()
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(command.ProcessState.ExitCode()).To(gomega.Equal(7))
		gomega.Expect(string(out)).To(gomega.Equal("done\n"))
		gomega.Expect(<-requests).To(gomega.MatchJSON(
			`{"v":1,"op":"logs","session":"` + waitSession + `"}`))
	}, ginkgo.SpecTimeout(20*time.Second))
})

func detachCommand(
	ctx context.Context, args []string, reply string,
) (command *exec.Cmd, requests <-chan string) {
	home, err := os.MkdirTemp("", "pool-")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(os.RemoveAll, home)
	dir := filepath.Join(home, "pools", "jobs")
	framework.ExpectNoError(os.MkdirAll(dir, 0o700))
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", filepath.Join(dir, "pool.sock"))
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(listener.Close)
	file := filepath.Join(home, "pool.yaml")
	framework.ExpectNoError(os.WriteFile(file, []byte(detachPoolFile), 0o600))
	args = append([]string{poolCommand}, args...)
	if args[1] == detachRunVerb {
		args = append(args, "--file", file, "--result-format", "json")
	}
	binary := framework.NewDefaultFramework("bin")
	//nolint:gosec // the binary under test
	command = exec.CommandContext(
		ctx, filepath.Join(binary.DevsyBinDir, binary.DevsyBinName), args...)
	command.Env = append(os.Environ(), "DEVSY_HOME="+home, "DEVSY_UI=")
	return command, servePoolStatus(listener, []string{reply})
}
