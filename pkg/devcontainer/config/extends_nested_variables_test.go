package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExtends_NestedVariablePaths(t *testing.T) {
	dir := t.TempDir()
	profiles := filepath.Join(dir, "profiles")
	require.NoError(t, os.Mkdir(profiles, 0o750))
	child := writeJSON(t, dir, "child.json", `{"extends":"profiles/profile.json"}`)
	writeJSON(
		t,
		profiles,
		"profile.json",
		`{"extends":"./${localEnv:DEVSY_NESTED_BASE:base-local}.json"}`,
	)
	writeJSON(t, profiles, "base-local.json", `{"image":"example:fallback"}`)
	writeJSON(t, profiles, "explicit.json", `{"image":"example:explicit"}`)

	t.Setenv("DEVSY_NESTED_BASE", "")
	require.NoError(t, os.Unsetenv("DEVSY_NESTED_BASE"))
	cfg, err := ParseDevContainerJSONFile(context.Background(), child)
	require.NoError(t, err)
	require.Equal(t, "example:fallback", cfg.Image)

	t.Setenv("DEVSY_NESTED_BASE", "explicit")
	cfg, err = ParseDevContainerJSONFile(context.Background(), child)
	require.NoError(t, err)
	require.Equal(t, "example:explicit", cfg.Image)

	writeJSON(
		t,
		profiles,
		"profile.json",
		`{"extends":"${localWorkspaceFolder}/${localWorkspaceFolderBasename}.json"}`,
	)
	writeJSON(t, profiles, "profiles.json", `{"image":"example:directory"}`)
	cfg, err = ParseDevContainerJSONFile(context.Background(), child)
	require.NoError(t, err)
	require.Equal(t, "example:directory", cfg.Image)
}

func TestExtends_NestedVariableCycle(t *testing.T) {
	dir := t.TempDir()
	child := writeJSON(t, dir, "child.json", `{"extends":"profile.json"}`)
	writeJSON(t, dir, "profile.json", `{"extends":"${localEnv:DEVSY_NESTED_CYCLE}.json"}`)
	t.Setenv("DEVSY_NESTED_CYCLE", "child")
	_, err := ParseDevContainerJSONFile(context.Background(), child)
	require.ErrorContains(t, err, "cycle detected")
}

func TestExtends_NestedVariableSharedBase(t *testing.T) {
	dir := t.TempDir()
	child := writeJSON(t, dir, "child.json", `{"extends":["one.json","two.json"]}`)
	writeJSON(t, dir, "base.json", `{"containerEnv":{"VALUE":"base"}}`)
	writeJSON(t, dir, "one.json", `{"extends":"base.json","containerEnv":{"VALUE":"one"}}`)
	writeJSON(t, dir, "two.json", `{"extends":"${localEnv:DEVSY_NESTED_SHARED}.json"}`)
	t.Setenv("DEVSY_NESTED_SHARED", "base")
	cfg, err := ParseDevContainerJSONFile(context.Background(), child)
	require.NoError(t, err)
	require.Equal(t, "one", cfg.ContainerEnv["VALUE"])
}

func TestExtends_NestedVariableRegistryRejected(t *testing.T) {
	dir := t.TempDir()
	child := writeJSON(t, dir, "child.json", `{"extends":"profile.json"}`)
	writeJSON(t, dir, "profile.json", `{"extends":"${localEnv:DEVSY_NESTED_REGISTRY}"}`)
	t.Setenv("DEVSY_NESTED_REGISTRY", "ghcr.io/example/base:1")
	_, err := ParseDevContainerJSONFile(context.Background(), child)
	require.ErrorIs(t, err, ErrExtendsEnvironment)
}
