package devcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelocateOverlayStructure(t *testing.T) {
	last := &config.DevContainerConfigWithPath{
		Path:   ".devcontainer/devcontainer.json",
		Config: &config.DevContainerConfig{},
	}
	last.Config.DockerComposeFile = []string{"stack.yml"}
	last.Config.Service = "app"
	at := func(folder string) string {
		c := config.CloneDevContainerConfig(last.Config)
		c.Origin = folder + "/.devcontainer/devcontainer.json"
		return structuralSignature(c)
	}
	opts := RelocateOverlayOptions{
		Last: last, Recorded: at("/a"), From: "/a", To: "/b",
		Rewrite: func(s string) string { return s },
	}

	moved, err := RelocateOverlayStructure(opts)

	require.NoError(t, err)
	assert.Equal(t, at("/b"), moved)
	opts.Recorded = at("/elsewhere")
	_, err = RelocateOverlayStructure(opts)
	assert.Error(t, err)
}
