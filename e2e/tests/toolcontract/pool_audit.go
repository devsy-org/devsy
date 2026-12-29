package toolcontract

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/signals/envelope"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	poolAuditDay      = "2026-11-23"
	poolAuditNextDay  = "2026-11-24"
	poolAuditSession  = "p-jobs-abcdefghij"
	poolAuditBoundary = poolAuditNextDay + "T00:00:00.000Z"
	poolAuditVersion  = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
)

var _ = ginkgo.Describe("pool audit windows", ginkgo.Label("tool-contract"), func() {
	f := framework.NewDefaultFramework("bin")
	var dir string

	ginkgo.BeforeEach(func() {
		if runtime.GOOS == "windows" {
			ginkgo.Skip("reading pool audit files is not supported on Windows")
		}
		dir = ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("DEVSY_HOME", dir)
		ginkgo.GinkgoT().Setenv("DEVSY_UI", "")
	})

	ginkgo.It("prints the shared boundary only in the second report", func(ctx context.Context) {
		boundary := poolAuditRecord(poolAuditSession, poolAuditBoundary)
		before := poolAuditRecord(poolAuditSession, poolAuditDay+"T23:59:59.999Z")
		other := poolAuditRecord("p-jobs-klmnopqrst", poolAuditBoundary)
		writePoolAuditDay(dir, poolAuditDay, boundary+other)
		writePoolAuditDay(dir, poolAuditNextDay, before)

		first, stderr, err := f.ExecCommandCapture(ctx, poolAuditArgs(
			dir,
			"--session",
			poolAuditSession,
			"--since",
			poolAuditDay,
			"--until",
			"2026-11-23T19:00:00-05:00",
		))
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), stderr)
		gomega.Expect(first).To(gomega.Equal(before))

		second, stderr, err := f.ExecCommandCapture(ctx, poolAuditArgs(
			dir,
			"--session",
			poolAuditSession,
			"--since",
			"2026-11-24T01:00:00+01:00",
			"--until",
			"2026-11-25",
		))
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), stderr)
		gomega.Expect(second).To(gomega.Equal(boundary))
	}, ginkgo.SpecTimeout(10*time.Second))

	ginkgo.It("rejects invalid windows without printing records", func(ctx context.Context) {
		writePoolAuditDay(
			dir,
			poolAuditNextDay,
			poolAuditRecord(poolAuditSession, poolAuditBoundary),
		)
		for _, tc := range []struct {
			until   string
			message string
		}{
			{"", "--until must be an RFC3339 timestamp or a YYYY-MM-DD UTC date"},
			{"2026-02-30", "--until must be an RFC3339 timestamp or a YYYY-MM-DD UTC date"},
			{"2026-11-23T19:00:00-05:00", "--until must be later than --since"},
			{poolAuditDay, "--until must be later than --since"},
		} {
			stdout, stderr, err := f.ExecCommandCapture(ctx, poolAuditArgs(dir,
				"--since", poolAuditNextDay, "--until="+tc.until))
			gomega.Expect(err).To(gomega.MatchError("exit status 1"))
			gomega.Expect(stdout).To(gomega.BeEmpty())
			gomega.Expect(stderr).To(gomega.ContainSubstring(tc.message))
		}
	}, ginkgo.SpecTimeout(10*time.Second))
})

func poolAuditArgs(dir string, filters ...string) []string {
	return append([]string{poolCommand, "audit", "--dir", dir}, filters...)
}

func writePoolAuditDay(dir, day, records string) {
	ginkgo.GinkgoHelper()
	framework.ExpectNoError(os.WriteFile(filepath.Join(dir, day+".jsonl"), []byte(records), 0o600))
}

func poolAuditRecord(session, timestamp string) string {
	ginkgo.GinkgoHelper()
	record := envelope.Envelope{
		V:             envelope.Version,
		Kind:          envelope.KindAudit,
		Type:          envelope.AuditSessionRequest,
		ID:            envelope.NewID(),
		Src:           "pool",
		TS:            timestamp,
		Session:       session,
		Pool:          sessionPoolName,
		Host:          "test-host",
		PolicyVersion: poolAuditVersion,
		ConfigVersion: poolAuditVersion,
		Actor:         &envelope.Actor{Kind: envelope.ActorAgent, ID: "test-agent"},
		Data: map[string]any{
			"devsy.request.id_hash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"devsy.request.outcome": "new",
			"devsy.agent.name":      "claude",
			"devsy.requester.kind":  "local_user",
			"user.id":               "operator",
			"vcs.repository.name":   "owner/name",
		},
	}
	body, err := record.MarshalJSON()
	framework.ExpectNoError(err)
	return string(body) + "\n"
}
