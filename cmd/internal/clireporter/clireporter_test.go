package clireporter

import (
	"bytes"
	"testing"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/stretchr/testify/suite"
)

type CLIReporterSuite struct {
	suite.Suite
}

func TestCLIReporterSuite(t *testing.T) {
	suite.Run(t, new(CLIReporterSuite))
}

func (s *CLIReporterSuite) TestNewJSONEnvelopeWritesStatusEvent() {
	var out bytes.Buffer
	r, err := NewJSONEnvelope(Options{
		Format:   "json",
		Out:      &out,
		Prefix:   "test",
		Pipeline: status.PipelineWorkspaceUp,
		Labels:   WorkspaceUpLabels(nil),
	})
	s.Require().NoError(err)

	r.Report(status.Event{Phase: status.PhaseReady, State: status.StateSucceeded})
	s.Contains(out.String(), `"phase":"ready"`)
}

func (s *CLIReporterSuite) TestWorkspaceUpLabelsMergesExtrasWithoutMutatingBase() {
	first := WorkspaceUpLabels(map[status.Phase]string{
		status.PhaseLaunchingIDE: "launching IDE",
	})
	second := WorkspaceUpLabels(nil)

	s.Equal("launching IDE", first[status.PhaseLaunchingIDE])
	s.NotContains(second, status.PhaseLaunchingIDE)
	s.Equal("ready", second[status.PhaseReady])
}
