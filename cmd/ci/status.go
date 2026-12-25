package ci

import (
	"io"

	"github.com/devsy-org/devsy/cmd/internal/clireporter"
	"github.com/devsy-org/devsy/internal/status"
)

func newStatusReporter(out io.Writer, verbose bool, noStatus bool) (status.Reporter, error) {
	return status.NewCLIReporter(status.CLIOptions{
		Format:   "plain",
		Out:      out,
		Prefix:   "ci",
		Verbose:  verbose,
		NoStatus: noStatus,
		Pipeline: status.PipelineWorkspaceUp,
		Labels: clireporter.WorkspaceUpLabels(map[status.Phase]string{
			status.PhaseRunningCommand:    "running command",
			status.PhaseDeletingWorkspace: "tearing down workspace",
		}),
		Envelope: func(status.Event) error { return nil },
	})
}
