package toolcontract

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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

const (
	waitSession     = "p-jobs-abcdefghij"
	waitKeySelector = "--request-id=build-42"
	waitRequest     = `{"v":1,"op":"status","session":"` + waitSession + `"}`
	waitKeyRequest  = `{"v":1,"op":"status","request_id":"build-42"}`
	waitQueued      = `{"v":1,"id":"` + waitSession + `","pool":"jobs","state":"queued",` +
		`"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"}`
	waitRunning = `{"v":1,"id":"` + waitSession + `","pool":"jobs","state":"busy",` +
		`"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:01Z"}`
	waitFinished = `{"v":1,"id":"` + waitSession + `","pool":"jobs","state":"reclaiming",` +
		`"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:02:00Z",` +
		`"end_reason":"completed","ended_at":"2026-01-01T00:02:00Z","exit_code":7}`
)

type poolWait struct {
	command        *exec.Cmd
	requests       <-chan string
	stdout, stderr bytes.Buffer
}

var _ = ginkgo.Describe("waiting for a pool session", ginkgo.Label("tool-contract"), func() {
	ginkgo.BeforeEach(func() {
		if runtime.GOOS != "linux" {
			ginkgo.Skip("pools are Linux only")
		}
	})

	ginkgo.It(
		"reports one failed job by request ID and exits successfully",
		func(ctx context.Context) {
			wait := startPoolWait(ctx, []string{waitKeySelector},
				waitStatus(waitQueued), waitStatus(waitRunning), waitStatus(waitFinished))
			gomega.Expect(wait.command.Wait()).To(gomega.Succeed(), wait.stderr.String())
			gomega.Expect(wait.stdout.String()).To(gomega.MatchJSON(waitFinished))
			expectPoolSession(wait.stdout.String())
			wait.expectRequests(waitKeyRequest, waitRequest, waitRequest)

			bySession := startPoolWait(ctx, []string{waitSession}, waitStatus(waitFinished))
			gomega.Expect(bySession.command.Wait()).To(gomega.Succeed(), bySession.stderr.String())
			gomega.Expect(wait.stdout.String()).To(gomega.Equal(bySession.stdout.String()))
			bySession.expectRequests(waitRequest)
		},
		ginkgo.SpecTimeout(20*time.Second),
	)

	ginkgo.It("returns a terminal first lookup by request ID", func(ctx context.Context) {
		wait := startPoolWait(ctx, []string{waitKeySelector}, waitStatus(waitFinished))
		gomega.Expect(wait.command.Wait()).To(gomega.Succeed(), wait.stderr.String())
		gomega.Expect(wait.stdout.String()).To(gomega.MatchJSON(waitFinished))
		wait.expectRequests(waitKeyRequest)
	}, ginkgo.SpecTimeout(20*time.Second))

	ginkgo.It("times out with only status requests", func(ctx context.Context) {
		wait := startPoolWait(
			ctx,
			[]string{waitKeySelector, "--timeout", "1500ms"},
			waitStatus(waitRunning),
		)
		wait.expectFailure("deadline_exceeded")
		gomega.Expect(wait.requests).To(gomega.Receive(gomega.MatchJSON(waitKeyRequest)))
		wait.expectRemainingSessionRequests()
	}, ginkgo.SpecTimeout(20*time.Second))

	ginkgo.It("stops on interrupt without cancelling the job", func(ctx context.Context) {
		wait := startPoolWait(ctx, []string{waitKeySelector}, waitStatus(waitRunning))
		gomega.Eventually(ctx, wait.requests).
			Should(gomega.Receive(gomega.MatchJSON(waitKeyRequest)))
		gomega.Eventually(ctx, wait.requests).Should(gomega.Receive(gomega.MatchJSON(waitRequest)))
		framework.ExpectNoError(wait.command.Process.Signal(os.Interrupt))
		wait.expectFailure("canceled")
		wait.expectRemainingSessionRequests()
	}, ginkgo.SpecTimeout(20*time.Second))

	ginkgo.It("fails for an unknown request ID", func(ctx context.Context) {
		wait := startPoolWait(ctx, []string{waitKeySelector},
			`{"type":"error","code":"invalid_request","message":"session is unavailable"}`)
		wait.expectFailure("invalid_request")
		wait.expectRequests(waitKeyRequest)
	}, ginkgo.SpecTimeout(20*time.Second))
})

func waitStatus(record string) string {
	return `{"type":"status","record":` + record + `}`
}

func (w *poolWait) expectFailure(code string) {
	gomega.ExpectWithOffset(1, w.command.Wait()).To(gomega.HaveOccurred())
	gomega.ExpectWithOffset(1, w.command.ProcessState.ExitCode()).To(gomega.Equal(1))
	gomega.ExpectWithOffset(1, w.stdout.String()).To(gomega.BeEmpty())
	gomega.ExpectWithOffset(1, lastObject(w.stderr.String())["code"]).To(gomega.Equal(code))
}

func (w *poolWait) expectRequests(want ...string) {
	gomega.ExpectWithOffset(1, w.requests).To(gomega.HaveLen(len(want)))
	for _, request := range want {
		gomega.ExpectWithOffset(1, <-w.requests).To(gomega.MatchJSON(request))
	}
}

func (w *poolWait) expectRemainingSessionRequests() {
	for len(w.requests) > 0 {
		gomega.ExpectWithOffset(1, <-w.requests).To(gomega.MatchJSON(waitRequest))
	}
}

func startPoolWait(ctx context.Context, selectorsAndFlags []string, replies ...string) *poolWait {
	home, err := os.MkdirTemp("", "pool-")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(os.RemoveAll, home)
	dir := filepath.Join(home, "pools", "jobs")
	framework.ExpectNoError(os.MkdirAll(dir, 0o700))
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", filepath.Join(dir, "pool.sock"))
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(listener.Close)

	binary := framework.NewDefaultFramework("bin")
	args := append(
		[]string{"pool", "wait", "jobs", "--result-format", "json"},
		selectorsAndFlags...)
	//nolint:gosec // the binary under test
	command := exec.CommandContext(
		ctx,
		filepath.Join(binary.DevsyBinDir, binary.DevsyBinName),
		args...,
	)
	command.Env = append(os.Environ(), "DEVSY_HOME="+home, "DEVSY_UI=")
	wait := &poolWait{command: command, requests: servePoolStatus(listener, replies)}
	command.Stdout, command.Stderr = &wait.stdout, &wait.stderr
	framework.ExpectNoError(command.Start())
	return wait
}

func servePoolStatus(listener net.Listener, replies []string) <-chan string {
	requests := make(chan string, 64)
	go func() {
		for i := 0; ; i++ {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			answerPoolStatus(conn, replies[min(i, len(replies)-1)], requests)
		}
	}()
	return requests
}

func answerPoolStatus(conn net.Conn, reply string, requests chan<- string) {
	defer func() { _ = conn.Close() }()
	if conn.SetDeadline(time.Now().Add(5*time.Second)) != nil {
		return
	}
	var request json.RawMessage
	if json.NewDecoder(conn).Decode(&request) == nil {
		requests <- string(request)
		_, _ = io.WriteString(conn, reply+"\n")
	}
}
