package toolcontract

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/toolcontract"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	poolCommand      = "pool"
	sessionPoolName  = "jobs"
	resultFormatFlag = "--result-format"
	jsonResult       = "json"
)

const finishedJob = `{"v":1,"id":"p-jobs-abcdefghij","pool":"jobs","state":"deleted",
	"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:02:03Z",
	"ended_at":"2026-01-01T00:02:00Z","end_reason":"completed","exit_code":7}`

var _ = ginkgo.Describe("pool session outcomes", ginkgo.Label("tool-contract"), func() {
	ginkgo.It("finds a finished job by request ID without replaying it", func(ctx context.Context) {
		listener := poolListener(ctx)
		f := framework.NewDefaultFramework("bin")
		for _, format := range []string{"text", jsonResult} {
			request := poolExchange(listener, `{"type":"status","record":`+finishedJob+`}`)
			out, err := f.ExecCommandOutput(ctx, []string{
				poolCommand,
				"status",
				sessionPoolName,
				"--request-id",
				"build-42",
				resultFormatFlag,
				format,
			})
			framework.ExpectNoError(err)
			gomega.Expect(<-request).
				To(gomega.MatchJSON(`{"v":1,"op":"status","request_id":"build-42"}`))
			if format == jsonResult {
				gomega.Expect(out).To(gomega.MatchJSON(finishedJob))
				expectPoolSession(out)
				continue
			}
			gomega.Expect(out).To(gomega.ContainSubstring("Session: p-jobs-abcdefghij"))
			gomega.Expect(out).To(gomega.ContainSubstring("Ended: 2026-01-01T00:02:00Z"))
			gomega.Expect(out).To(gomega.ContainSubstring("Exit code: 7"))
		}
	}, ginkgo.SpecTimeout(20*time.Second))

	ginkgo.It("reports an incomplete session list in JSON", func(ctx context.Context) {
		request := poolExchange(poolListener(ctx),
			`{"type":"list","sessions":[`+finishedJob+`],"truncated":true}`)
		out, err := framework.NewDefaultFramework("bin").ExecCommandOutput(ctx,
			[]string{poolCommand, "list", sessionPoolName, resultFormatFlag, jsonResult})
		framework.ExpectNoError(err)
		gomega.Expect(<-request).To(gomega.MatchJSON(`{"v":1,"op":"list"}`))
		contract, err := toolcontract.Load()
		framework.ExpectNoError(err)
		list := decode[map[string]any](out)
		framework.ExpectNoError(contract.CheckOutput("poolSessionList", list))
		gomega.Expect(list["truncated"]).To(gomega.BeTrue())
		gomega.Expect(list["sessions"]).To(gomega.Equal([]any{decode[map[string]any](finishedJob)}))
	}, ginkgo.SpecTimeout(10*time.Second))

	ginkgo.It(
		"distinguishes deletion from the exit code in the session list",
		func(ctx context.Context) {
			request := poolExchange(
				poolListener(ctx),
				`{"type":"list","sessions":[`+finishedJob+`]}`,
			)
			out, err := framework.NewDefaultFramework("bin").ExecCommandOutput(ctx,
				[]string{poolCommand, "list", sessionPoolName, resultFormatFlag, "text"})
			framework.ExpectNoError(err)
			gomega.Expect(<-request).To(gomega.MatchJSON(`{"v":1,"op":"list"}`))
			gomega.Expect(out).
				To(gomega.MatchRegexp(`p-jobs-abcdefghij +deleted +\S+ +completed +7\n`))
		},
		ginkgo.SpecTimeout(10*time.Second),
	)
})

func expectPoolSession(out string) {
	contract, err := toolcontract.Load()
	framework.ExpectNoError(err)
	framework.ExpectNoError(contract.CheckOutput("poolSession", decode[map[string]any](out)))
}

func poolListener(ctx context.Context) net.Listener {
	home, err := os.MkdirTemp("", "pool-")
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(os.RemoveAll, home)
	ginkgo.GinkgoT().Setenv("DEVSY_HOME", home)
	dir := filepath.Join(home, "pools", sessionPoolName)
	framework.ExpectNoError(os.MkdirAll(dir, 0o700))
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", filepath.Join(dir, "pool.sock"))
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(listener.Close)
	return listener
}

func poolExchange(listener net.Listener, response string) <-chan string {
	request := make(chan string, 1)
	go func() {
		defer close(request)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if conn.SetDeadline(time.Now().Add(5*time.Second)) != nil {
			return
		}
		var frame json.RawMessage
		if json.NewDecoder(conn).Decode(&frame) == nil {
			request <- string(frame)
			_, _ = io.WriteString(conn, response+"\n")
		}
	}()
	return request
}
