package devcontainer

import (
	"testing"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap/zapcore"
)

func TestReusingARecoveryContainerSaysHowToRebuild(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.WarnLevel)
	r := &runner{}

	r.noteRecoveryContainer(&config.ContainerDetails{})
	assert.False(t, r.recovering)
	assert.Zero(t, logs.Len())

	r.noteRecoveryContainer(&config.ContainerDetails{Config: config.ContainerDetailsConfig{
		Labels: map[string]string{pkgconfig.DockerRecoveryLabel: pkgconfig.LabelValueTrue},
	}})
	assert.True(t, r.recovering)
	assert.Equal(t, 1, logs.FilterMessageSnippet("--recreate").Len())
}
