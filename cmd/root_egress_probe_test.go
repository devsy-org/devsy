package cmd

import (
	"io"
	"os"
	"testing"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/suite"
)

type EgressProbeCLISuite struct{ suite.Suite }

func TestEgressProbeCLISuite(t *testing.T) { suite.Run(t, new(EgressProbeCLISuite)) }

func (s *EgressProbeCLISuite) TestUsageExitCodeAndOutput() {
	s.assertProbeUsage("127.0.0.1:3128")
}

func (s *EgressProbeCLISuite) TestInheritedFlagRejected() {
	s.assertProbeUsage("10.0.0.1:3128", names.FlagValue(names.LogLevel, "debug"))
}

func (s *EgressProbeCLISuite) assertProbeUsage(proxy string, args ...string) {
	t := s.T()
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)

	originalArgs, originalStderr := os.Args, os.Stderr
	t.Cleanup(func() { os.Args, os.Stderr = originalArgs, originalStderr })
	os.Args = append(
		[]string{devsy, cliruntime.InternalCommand, probe.CommandName, "--proxy", proxy},
		args...)

	read, write, err := os.Pipe()
	s.Require().NoError(err)
	defer func() { _ = read.Close() }()
	defer func() { _ = write.Close() }()
	os.Stderr = write
	code := run()
	os.Stderr = originalStderr
	s.Require().NoError(write.Close())
	output, err := io.ReadAll(read)
	s.Require().NoError(err)
	s.Equal(2, code)
	s.Equal("expected only --proxy with a private IP address and nonzero port\n", string(output))
}
