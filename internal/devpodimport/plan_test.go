package devpodimport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const devpodConfig = `
defaultContext: default
contexts:
  default:
    defaultProvider: cloud
    options:
      TELEMETRY: {value: "false"}
      SSH_INJECT_GIT_CREDENTIALS: {value: "false"}
      AGENT_URL: {value: "https://example.com/devpod"}
      UNKNOWN_OPTION: {value: "x"}
    providers:
      cloud:
        options:
          TOKEN: {value: "s3cret", userProvided: true}
          REGION: {value: "nbg1"}
          AGENT_PATH: {value: "/home/me/.devpod/devpod", userProvided: true}
          OLD: {value: "1", userProvided: true}
`

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func devpodHome(t *testing.T) string {
	t.Helper()
	t.Setenv(envConfig, "")
	home := t.TempDir()
	write(t, filepath.Join(home, "config.yaml"), devpodConfig)
	base := filepath.Join(home, "contexts", "default")
	for name, record := range map[string]string{
		"cloud":  `{"name":"cloud","source":{"github":"loft-sh/devpod-provider-aws"}}`,
		"helper": `{"name":"helper","source":{"url":"https://example.com/helper.yaml?token=qs-4711"}}`,
		"gone":   `{"name":"gone","source":{"file":"/does/not/exist.yaml"}}`,
		"broken": `{`,
	} {
		write(t, filepath.Join(base, "providers", name, "provider.json"), record)
	}
	for id, record := range map[string]string{
		"app": `{"provider":{"name":"cloud"},"machine":{"machineId":"m1"},"ide":{"name":"vscode"},
			"source":{"gitRepository":"https://me@example.com/o/r","gitBranch":"main","gitSubDir":"sub"}}`,
		"box":  `{"provider":{"name":"helper"},"source":{"localFolder":"/src/my app"}}`,
		"held": `{"source":{"container":"abc"}}`,
		"pro":  `{"pro":{},"source":{"image":"alpine"}}`,
	} {
		write(t, filepath.Join(base, "workspaces", id, "workspace.json"), record)
	}
	return home
}

func fakeResolve(_ context.Context, source string) (*Manifest, error) {
	manifest := &Manifest{Config: &provider.ProviderConfig{Options: map[string]*types.Option{
		"TOKEN":      {Password: true},
		"AGENT_PATH": {},
	}}}
	switch source {
	case "aws":
		return manifest, nil
	case "https://example.com/helper.yaml?token=qs-4711":
		manifest.Raw = []byte(`command: ["${DEVPOD} helper"]`)
		return manifest, nil
	}
	return nil, errors.New("unexpected source " + source)
}

func newPlan(t *testing.T, devsy *config.Config) *Plan {
	t.Helper()
	planner := &Planner{
		Devsy:    devsy,
		Resolve:  fakeResolve,
		Existing: func(string, string) bool { return false },
	}
	plan, err := planner.Plan(context.Background(), devpodHome(t))
	require.NoError(t, err)
	require.Len(t, plan.Contexts, 1)
	return plan
}

func TestPlanCarriesSettingsAndProviders(t *testing.T) {
	planned := newPlan(t, &config.Config{}).Contexts[0]

	assert.Equal(t, ActionAdd, planned.Action)
	assert.Equal(t, "cloud", planned.DefaultProvider)
	require.Len(t, planned.Options, 2)
	assert.Equal(t, "SSH_INJECT_GIT_CREDENTIALS", planned.Options[0].Name)
	assert.Equal(t, "false", planned.Options[0].Value)

	providers := map[string]*Provider{}
	for _, item := range planned.Providers {
		providers[item.Name] = item
	}
	require.Len(t, providers, 3)
	cloud := providers["cloud"]
	assert.Equal(t, ActionAdd, cloud.Action)
	assert.Equal(t, "aws", cloud.Source)
	require.Len(t, cloud.Options, 1)
	assert.Equal(t, "s3cret", cloud.Options[0].Raw())
	require.Len(t, cloud.NotCarried, 2)
	assert.Equal(t, ActionSkip, providers["helper"].Action)
	assert.Equal(t, ActionSkip, providers["gone"].Action)
	require.Len(t, planned.Warnings, 1)

	encoded, err := json.Marshal(planned)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "s3cret")
	assert.NotContains(t, string(encoded), "qs-4711")
	assert.NotContains(t, string(encoded), "me@")
}

func TestPlanDescribesWorkspaces(t *testing.T) {
	workspaces := map[string]*Workspace{}
	for _, item := range newPlan(t, &config.Config{}).Contexts[0].Workspaces {
		workspaces[item.ID] = item
	}

	assert.Equal(t,
		"devsy workspace up --context default --id app "+
			"--source git:https://example.com/o/r@main@subpath:sub --provider cloud --ide vscode",
		workspaces["app"].Command)
	assert.Contains(t, strings.Join(workspaces["app"].Notes, " "), "m1")
	assert.Equal(t,
		"devsy workspace up --context default --id box --source 'local:/src/my app'",
		workspaces["box"].Command)
	assert.Empty(t, workspaces["held"].Command)
	assert.Empty(t, workspaces["pro"].Command)
}

func TestPlanKeepsDevsyChoices(t *testing.T) {
	devsy := &config.Config{Contexts: map[string]*config.ContextConfig{"default": {
		DefaultProvider: "docker",
		Options:         map[string]config.OptionValue{"TELEMETRY": {Value: "true"}},
	}}}

	planned := newPlan(t, devsy).Contexts[0]

	assert.Equal(t, ActionKeep, planned.Action)
	assert.Empty(t, planned.DefaultProvider)
	require.Len(t, planned.Options, 1)
}

func TestPlanWithoutDevPod(t *testing.T) {
	t.Setenv(envConfig, "")
	planner := &Planner{Devsy: &config.Config{}}

	_, err := planner.Plan(context.Background(), t.TempDir())

	assert.ErrorIs(t, err, ErrNotFound)
}
