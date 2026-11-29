package cmd

import (
	"bytes"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/probe"
	"github.com/stretchr/testify/suite"
)

type EgressProbeCLISuite struct{ suite.Suite }

func TestEgressProbeCLISuite(t *testing.T) { suite.Run(t, new(EgressProbeCLISuite)) }

func (s *EgressProbeCLISuite) TestUsageExitCodeAndOutput() {
	root, _ := BuildRoot()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{internalCommand, probe.CommandName, "--proxy", "127.0.0.1:3128"})
	s.Equal(2, runEgressProbeCLI(root))
	s.Empty(stdout.String())
	s.Equal("expected only --proxy with a private IP address and nonzero port\n", stderr.String())
}
