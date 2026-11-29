package telemetry

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/version"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
)

func TestTelemetryOffFollowsTheAnnotationAndTheEnvironment(t *testing.T) {
	t.Setenv(config.EnvDisableTelemetry, "")
	plain := &cobra.Command{Use: "plain"}
	marked := &cobra.Command{Use: "marked", Annotations: NoTelemetryAnnotation()}

	assert.False(t, telemetryOff(plain))
	assert.False(t, telemetryOff(nil))
	assert.True(t, telemetryOff(marked))

	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	assert.True(t, telemetryOff(plain))
	assert.True(t, telemetryOff(nil))
}

type BootstrapSuite struct {
	suite.Suite
}

func TestBootstrapSuite(t *testing.T) {
	suite.Run(t, new(BootstrapSuite))
}

func (s *BootstrapSuite) TestBootstrapCLIHonorsTelemetryOptOut() {
	devVersion := version.DevVersion
	s.T().Cleanup(func() { version.DevVersion = devVersion })
	version.DevVersion = version.GetVersion() + "-dev-test"
	s.T().Setenv(config.EnvUI, config.BoolTrue)
	s.T().Setenv(config.EnvDisableTelemetry, "")

	plain := &cobra.Command{Use: "plain"}
	marked := &cobra.Command{Use: "marked", Annotations: NoTelemetryAnnotation()}
	s.IsType(&cliCollector{}, BootstrapCLI(plain))
	s.IsType(&noopCollector{}, BootstrapCLI(marked))

	s.T().Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	s.IsType(&noopCollector{}, BootstrapCLI(plain))
}
