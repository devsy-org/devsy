package up

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/status"
	devsyconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	timelineJSONFlag    = "--result-format=json"
	timelineLogsCommand = "logs"
)

type timelineOperation struct {
	id        string
	started   int
	succeeded int
}

func (dtc *dockerTestContext) checkDetachedNoIDETimeline(ctx context.Context) {
	workspace, err := setupWorkspace("tests/up/testdata/docker", dtc.initialDir, dtc.f)
	framework.ExpectNoError(err)

	stdout, _, err := dtc.f.ExecCommandCapture(ctx, []string{
		cmdWorkspace, "up", workspace, "--trust", "--detach", "--ide=none", "--ide-launch=auto",
		timelineJSONFlag,
	})
	framework.ExpectNoError(err, "submit detached no-IDE launch")
	var submitted config.TaskEnvelope
	framework.ExpectNoError(json.Unmarshal([]byte(stdout), &submitted), "decode detached task")
	gomega.Expect(submitted.Kind).To(gomega.Equal(config.KindTask))
	gomega.Expect(submitted.ID).NotTo(gomega.BeEmpty())
	ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
		_ = dtc.f.DevsyWorkspaceTaskCancel(cleanupCtx, submitted.ID)
	})

	framework.SetEnvForSpec(devsyconfig.EnvUI, "true")
	stdout, _, err = dtc.f.ExecCommandCapture(ctx, []string{
		cmdWorkspace, "operation", timelineLogsCommand, submitted.ID,
		"--follow", timelineJSONFlag, noStatusFlag,
	})
	framework.ExpectNoError(err, "follow detached no-IDE launch")
	expectNoIDETimeline(readFollowedLaunchEvents(stdout))
}

func readFollowedLaunchEvents(stdout string) []status.Event {
	var events []status.Event
	resultSeen := false
	for line := range strings.SplitSeq(stdout, "\n") {
		if event, ok := config.ParseStatusLine(line); ok {
			gomega.Expect(resultSeen).To(gomega.BeFalse(), "late %s status", event.Phase)
			gomega.Expect(event.Phase).NotTo(
				gomega.Equal(status.PhaseLaunchingIDE), "no-IDE launch reported %s", event.State,
			)
			events = append(events, event)
			continue
		}
		var envelope config.ResultEnvelope
		if json.Unmarshal([]byte(line), &envelope) != nil {
			continue
		}
		switch envelope.Kind {
		case config.KindStatus:
			ginkgo.Fail("invalid launch status envelope")
		case config.KindError:
			ginkgo.Fail("unexpected terminal error envelope")
		case config.KindResult:
			gomega.Expect(resultSeen).To(gomega.BeFalse(), "duplicate terminal result")
			gomega.Expect(envelope.Outcome).To(gomega.Equal("success"))
			resultSeen = true
		}
	}
	gomega.Expect(resultSeen).To(gomega.BeTrue(), "missing terminal result")
	return events
}

func expectNoIDETimeline(events []status.Event) {
	preparation := expectTimelineOperation(events, status.PhasePreparingDevContainer, "")
	for _, phase := range [...]status.Phase{
		status.PhaseStartingContainer,
		status.PhaseInjectingAgent,
		status.PhaseRunningLifecycleHook,
	} {
		child := expectTimelineOperation(events, phase, preparation.id)
		gomega.Expect(child.id).
			NotTo(gomega.Equal(preparation.id), "%s cannot be its own parent", phase)
		gomega.Expect(child.started).To(
			gomega.BeNumerically(">", preparation.started), "%s started outside preparation", phase,
		)
		gomega.Expect(child.succeeded).To(
			gomega.BeNumerically("<", preparation.succeeded),
			"%s finished outside preparation", phase,
		)
	}

	configured := expectTimelineOperation(events, status.PhaseConfiguringWorkspace, "")
	ready := expectTimelineOperation(events, status.PhaseReady, "")
	gomega.Expect(ready.id).NotTo(
		gomega.BeElementOf(preparation.id, configured.id), "Ready must have its own operation ID",
	)
	gomega.Expect(ready.started).To(
		gomega.BeNumerically(">", max(preparation.succeeded, configured.succeeded)),
		"Ready started before preparation and workspace configuration completed",
	)
}

func expectTimelineOperation(
	events []status.Event,
	phase status.Phase,
	parentID string,
) timelineOperation {
	var positions [2]int
	count := 0
	for i, event := range events {
		if event.Phase != phase || (phase == status.PhaseRunningLifecycleHook && event.Step != "") {
			continue
		}
		gomega.Expect(count).
			To(gomega.BeNumerically("<", len(positions)), "extra %s transition", phase)
		positions[count] = i
		count++
	}
	gomega.Expect(count).To(gomega.Equal(len(positions)), "%s must start and succeed once", phase)
	start, finish := events[positions[0]], events[positions[1]]
	gomega.Expect(start.Pipeline).To(gomega.Equal(status.PipelineWorkspaceUp))
	gomega.Expect(finish.Pipeline).To(gomega.Equal(start.Pipeline))
	gomega.Expect(start.State).To(gomega.Equal(status.StateStarted), "%s first transition", phase)
	gomega.Expect(finish.State).
		To(gomega.Equal(status.StateSucceeded), "%s second transition", phase)
	gomega.Expect(start.OperationID).NotTo(gomega.BeEmpty(), "%s operation ID", phase)
	gomega.Expect(finish.OperationID).
		To(gomega.Equal(start.OperationID), "%s completion operation ID", phase)
	gomega.Expect(start.ParentOperationID).To(gomega.Equal(parentID), "%s start parent", phase)
	gomega.Expect(finish.ParentOperationID).
		To(gomega.Equal(parentID), "%s completion parent", phase)
	return timelineOperation{id: start.OperationID, started: positions[0], succeeded: positions[1]}
}
