package core

import (
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

func TestSortByLastUsedPutsNewestFirst(t *testing.T) {
	now := time.Now()
	workspaces := []*provider.Workspace{
		{ID: "old", LastUsedTimestamp: types.NewTime(now.Add(-time.Hour))},
		{ID: "new", LastUsedTimestamp: types.NewTime(now)},
	}

	sortByLastUsed(workspaces)

	assert.Equal(t, "new", workspaces[0].ID)
	assert.Equal(t, "old", workspaces[1].ID)
}
