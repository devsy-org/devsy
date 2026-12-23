package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResultSubstitutionContextKeepsOnlyBuildPathVariables(t *testing.T) {
	ctx := &SubstitutionContext{
		LocalWorkspaceFolder: "/workspace",
		Env: map[string]string{
			"BUILD_ROOT": "/src",
			"API_TOKEN":  "secret-value",
		},
	}
	raw := &DevContainerConfig{}
	raw.Context = "${localEnv:BUILD_ROOT}/app"

	got := ResultSubstitutionContext(ctx, raw)

	require.NotNil(t, got)
	assert.Equal(t, map[string]string{"BUILD_ROOT": "/src"}, got.Env)
	assert.Equal(t, "/workspace", got.LocalWorkspaceFolder)
	assert.Contains(t, ctx.Env, "API_TOKEN")
}

func TestResultSubstitutionContextDropsAllWithoutReferences(t *testing.T) {
	ctx := &SubstitutionContext{Env: map[string]string{"API_TOKEN": "secret-value"}}

	assert.Empty(t, ResultSubstitutionContext(ctx, &DevContainerConfig{}).Env)
	assert.Empty(t, ResultSubstitutionContext(ctx, nil).Env)
	assert.Nil(t, ResultSubstitutionContext(nil, nil))
}
