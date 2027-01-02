package codingagent_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/devsy-org/devsy/internal/codingagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type catalogAgent struct {
	Task string `json:"task"`
}

func TestCatalogNamesEveryBuiltInAgent(t *testing.T) {
	raw, err := os.ReadFile("../../sites/images-devsy-sh/src/catalog.json")
	require.NoError(t, err)
	var catalog struct {
		Agents []catalogAgent `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(raw, &catalog))

	var tasks []string
	for _, agent := range catalog.Agents {
		if agent.Task != "" {
			tasks = append(tasks, agent.Task)
		}
	}
	slices.Sort(tasks)

	assert.Equal(t, codingagent.Names(), tasks)
}
