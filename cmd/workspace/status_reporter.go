package workspace

import (
	"io"

	"github.com/devsy-org/devsy/cmd/internal/clireporter"
	"github.com/devsy-org/devsy/internal/status"
)

const workspaceStatusPrefix = "workspace"

// newWorkspaceStatusReporter centralizes semantic progress presentation for
// workspace commands that expose a result stream.
func newWorkspaceStatusReporter(
	resultFormat string,
	out io.Writer,
	verbose bool,
	noStatus bool,
) (status.Reporter, error) {
	return clireporter.NewJSONEnvelope(clireporter.Options{
		Format:   resultFormat,
		Out:      out,
		Prefix:   workspaceStatusPrefix,
		Verbose:  verbose,
		NoStatus: noStatus,
		Pipeline: status.PipelineWorkspaceUp,
		Labels: map[status.Phase]string{
			status.PhaseRunningCommand:      "running command",
			status.PhaseBuildingImage:       "building devcontainer",
			status.PhaseStoppingWorkspace:   "stopping workspace",
			status.PhaseDeletingWorkspace:   "deleting workspace",
			status.PhaseRebuildingWorkspace: "rebuilding workspace",
			status.PhaseResettingWorkspace:  "resetting workspace",
			status.PhaseImportingWorkspace:  "importing workspace",
			status.PhaseReady:               "ready",
		},
	})
}
