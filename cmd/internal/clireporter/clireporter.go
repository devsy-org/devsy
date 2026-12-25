package clireporter

import (
	"io"
	"maps"

	"github.com/devsy-org/devsy/internal/status"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
)

// Options configures a CLI status reporter that writes JSON status envelopes
// via devcconfig.WriteStatusJSON.
type Options struct {
	Format   string
	Out      io.Writer
	Prefix   string
	Verbose  bool
	NoStatus bool
	Pipeline status.Pipeline
	Labels   map[status.Phase]string
}

// NewJSONEnvelope builds a CLI status reporter wired to devcconfig.WriteStatusJSON.
func NewJSONEnvelope(opts Options) (status.Reporter, error) {
	return status.NewCLIReporter(status.CLIOptions{
		Format:   opts.Format,
		Out:      opts.Out,
		Prefix:   opts.Prefix,
		Verbose:  opts.Verbose,
		NoStatus: opts.NoStatus,
		Pipeline: opts.Pipeline,
		Labels:   opts.Labels,
		Envelope: func(e status.Event) error {
			return devcconfig.WriteStatusJSON(opts.Out, e)
		},
	})
}

// WorkspaceUpLabels returns a fresh copy of the core workspace-up phase labels
// merged with any caller-supplied extra labels.
func WorkspaceUpLabels(extra map[status.Phase]string) map[status.Phase]string {
	labels := map[status.Phase]string{
		status.PhaseCloningRepository:     "cloning repository",
		status.PhaseResolvingConfig:       "resolving devcontainer config",
		status.PhaseInitializeCommand:     "running initializeCommand",
		status.PhasePreparingDevContainer: "preparing devcontainer",
		status.PhaseBuildingImage:         "building image",
		status.PhaseStartingContainer:     "starting container",
		status.PhaseInjectingAgent:        "injecting agent",
		status.PhaseRunningLifecycleHook:  "running lifecycle hooks",
		status.PhaseWaitingFor:            "waiting for readiness",
		status.PhaseReady:                 "ready",
	}
	maps.Copy(labels, extra)
	return labels
}
