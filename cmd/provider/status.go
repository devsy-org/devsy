package provider

import (
	"io"

	"github.com/devsy-org/devsy/cmd/internal/clireporter"
	"github.com/devsy-org/devsy/internal/status"
)

// newStatusReporter drives provider progress output: one NDJSON status line
// per phase transition in JSON mode, human-readable info lines otherwise.
func newStatusReporter(
	resultFormat string,
	out io.Writer,
	verbose bool,
	noStatus bool,
) (status.Reporter, error) {
	return clireporter.NewJSONEnvelope(clireporter.Options{
		Format:   resultFormat,
		Out:      out,
		Prefix:   "provider",
		Verbose:  verbose,
		NoStatus: noStatus,
		Pipeline: status.PipelineProvider,
		Labels:   phaseLabels,
	})
}

var phaseLabels = map[status.Phase]string{
	status.PhaseInstallingProvider: "installing provider",
	status.PhaseResolvingOptions:   "resolving options",
	status.PhaseRunningInit:        "running provider init",
	status.PhaseReady:              "ready",
}
