package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/toolcontract"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type toolSchema struct {
	Properties map[string]any `json:"properties"`
	Required   []string       `json:"required"`
}

func TestToolInputsKeepTheContract(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	contract, err := toolcontract.Load()
	require.NoError(t, err)
	listed, err := connectServer(ctx, t).ListTools(ctx, nil)
	require.NoError(t, err)

	schemas := map[string]toolSchema{}
	for _, tool := range listed.Tools {
		data, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		var schema toolSchema
		require.NoError(t, json.Unmarshal(data, &schema))
		schemas[tool.Name] = schema
	}
	for name, want := range contract.MCPTools {
		schema, ok := schemas[name]
		if !assert.True(t, ok, "MCP tool %s is gone, see the tool contract", name) {
			continue
		}
		for _, property := range slices.Concat(want.Required, want.Optional) {
			assert.Contains(t, schema.Properties, property, "MCP tool %s", name)
		}
		assert.Subset(t, want.Required, schema.Required, "MCP tool %s needs a new input", name)
	}
}
