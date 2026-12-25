package ssh

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("devsy ssh session recovery", ginkgo.Label("ssh"), ginkgo.Ordered, func() {
	var initialDir string

	ginkgo.BeforeEach(func() {
		if runtime.GOOS != "linux" {
			ginkgo.Skip("cutting the transport needs /proc")
		}
		var err error
		initialDir, err = os.Getwd()
		framework.ExpectNoError(err)
	})

	ginkgo.It(
		"should keep the same remote process when the transport is cut",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

			session := startSession(ctx, f, tempDir, `echo $$; sleep 15; echo $$`)
			before := session.line()
			gomega.Eventually(func() int {
				return killDockerExec(session.cmd.Process.Pid)
			}).WithContext(ctx).Should(gomega.BeNumerically(">", 0))

			gomega.Expect(session.line()).To(gomega.Equal(before))
			framework.ExpectNoError(session.cmd.Wait())
		},
	)

	ginkgo.It(
		"should exit with the signal's code when interrupted",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
		func(ctx ginkgo.SpecContext) {
			f, tempDir := setupSSHWorkspace(ctx, initialDir, "tests/ssh/testdata/local-test")
			framework.ExpectNoError(f.DevsyUp(ctx, tempDir))

			session := startSession(ctx, f, tempDir, `echo ready; exec sleep 60`)
			gomega.Expect(session.line()).To(gomega.Equal("ready"))
			framework.ExpectNoError(session.cmd.Process.Signal(syscall.SIGTERM))

			_ = session.cmd.Wait()
			gomega.Expect(session.cmd.ProcessState.ExitCode()).To(gomega.Equal(143))
		},
	)
})

type runningSession struct {
	cmd    *exec.Cmd
	output *bufio.Reader
}

func startSession(
	ctx context.Context,
	f *framework.Framework,
	workspace, command string,
) runningSession {
	ginkgo.GinkgoHelper()
	//nolint:gosec // G204: runs the devsy binary under test
	cmd := exec.CommandContext(ctx, filepath.Join(f.DevsyBinDir, f.DevsyBinName),
		cmdWorkspace, cmdSSH, names.Flag(names.Command), command, workspace)
	stdout, err := cmd.StdoutPipe()
	framework.ExpectNoError(err)
	cmd.Stderr = ginkgo.GinkgoWriter
	framework.ExpectNoError(cmd.Start())
	ginkgo.DeferCleanup(func() { _ = cmd.Process.Kill() })
	return runningSession{cmd: cmd, output: bufio.NewReader(stdout)}
}

func (s runningSession) line() string {
	ginkgo.GinkgoHelper()
	line, err := s.output.ReadString('\n')
	if err != io.EOF {
		framework.ExpectNoError(err)
	}
	return strings.TrimSpace(line)
}

const dockerProgram = "docker"

func killDockerExec(ancestor int) int {
	killed := 0
	entries, err := filepath.Glob("/proc/[0-9]*")
	if err != nil {
		return 0
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(filepath.Base(entry))
		if err != nil || !descendsFrom(pid, ancestor) || !isDockerExec(entry) {
			continue
		}
		if process, err := os.FindProcess(pid); err == nil && process.Kill() == nil {
			killed++
		}
	}
	return killed
}

func isDockerExec(entry string) bool {
	//nolint:gosec // G304: a /proc path built from a numeric directory name
	raw, err := os.ReadFile(filepath.Join(entry, "cmdline"))
	if err != nil {
		return false
	}
	args := strings.Split(string(raw), "\x00")
	return len(args) > 1 && filepath.Base(args[0]) == dockerProgram && args[1] == "exec"
}

func descendsFrom(pid, ancestor int) bool {
	for pid > 1 {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return false
		}
		_, rest, _ := strings.CutLast(string(raw), ")")
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			return false
		}
		if pid, err = strconv.Atoi(fields[1]); err != nil {
			return false
		}
		if pid == ancestor {
			return true
		}
	}
	return false
}
