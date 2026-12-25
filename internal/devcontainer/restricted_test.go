package devcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckRestrictedMergedOnlyWhenRequested(t *testing.T) {
	yes := true
	merged := &config.MergedDevContainerConfig{}
	merged.Privileged = &yes
	requested := UpOptions{RestrictHostAccess: true}

	require.NoError(t, checkRestrictedMerged(UpOptions{}, merged, nil, ""))
	assert.ErrorIs(t,
		checkRestrictedMerged(requested, merged, nil, ""), restricted.ErrHostAccess)
}
