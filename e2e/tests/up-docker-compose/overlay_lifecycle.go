//go:build linux || darwin || unix

package up

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/devcontainer"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/docker/docker/api/types/container"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func (tc *testContext) verifyMissingComposeOverride(
	ctx context.Context,
	workspace string,
	before *container.InspectResponse,
) {
	framework.ExpectNoError(tc.f.DevsyWorkspaceStop(ctx, workspace))
	var override string
	for file := range strings.SplitSeq(before.Config.Labels[pkgconfig.ComposeConfigFilesLabel], ",") {
		if strings.HasPrefix(filepath.Base(file), devcontainer.FeaturesStartOverrideFilePrefix) {
			override = file
			break
		}
	}
	gomega.Expect(override).NotTo(gomega.BeEmpty())
	// #nosec G304 -- this override belongs to the test-owned workspace.
	contents, err := os.ReadFile(override)
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(func() {
		// #nosec G703 -- restore only the generated override of the test-owned workspace.
		framework.ExpectNoError(os.WriteFile(override, contents, 0o600))
	})
	framework.ExpectNoError(os.Remove(override))
	_, stderr, err := tc.f.ExecCommandDiagnosticCapture(ctx, []string{
		"workspace", "ssh", workspace, "--command", "true", flagDebug,
	})
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(hasMissingComposeProjectEvent(stderr)).To(
		gomega.BeTrue(), "expected the structured missing Compose project error",
	)
	after, err := tc.inspectContainer(ctx, []string{before.ID})
	framework.ExpectNoError(err)
	gomega.Expect(after.ID).To(gomega.Equal(before.ID))
	gomega.Expect(after.Image).To(gomega.Equal(before.Image))
	gomega.Expect(after.State.Running).To(gomega.BeFalse())
}

func hasMissingComposeProjectEvent(stderr string) bool {
	for line := range strings.SplitSeq(stderr, "\n") {
		var event struct {
			Kind    string
			Outcome string
			Message string
		}
		if json.Unmarshal([]byte(line), &event) == nil &&
			event.Kind == "error" && event.Outcome == "error" &&
			strings.Contains(event.Message, "saved project files are unavailable") {
			return true
		}
	}
	return false
}
