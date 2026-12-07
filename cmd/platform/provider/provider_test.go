package provider

import (
	"fmt"
	"strings"
	"testing"

	rootflags "github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/platform"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

const (
	agentAnnotation = config.AgentExecutedAnnotation
	envConfigFile   = "from-env.json"
)

func newTestGlobalFlags() *flags.GlobalFlags {
	return &flags.GlobalFlags{GlobalFlags: &rootflags.GlobalFlags{}}
}

func describeCommandTree(c *cobra.Command) string {
	var lines []string
	for _, sub := range c.Commands() {
		var flagNames []string
		sub.Flags().VisitAll(func(f *pflag.Flag) { flagNames = append(flagNames, f.Name) })
		lines = append(lines, fmt.Sprintf(
			"%s | %s | hidden=%t | flags=%s",
			sub.Use, sub.Short, sub.Hidden, strings.Join(flagNames, ","),
		))
	}
	return strings.Join(lines, "\n")
}

func TestNewPlatformProviderCmdTree(t *testing.T) {
	c := NewPlatformProviderCmd(newTestGlobalFlags())

	require.Equal(t, "provider", c.Use)
	require.Equal(t, "Devsy Platform provider commands", c.Short)
	require.True(t, c.Hidden)
	require.Error(t, c.Args(c, []string{"extra"}))
	require.NoError(t, c.Args(c, nil))
	want := []string{
		"create | Devsy Platform Provider create commands | hidden=true | flags=",
		"delete | Runs delete on a workspace | hidden=true | flags=",
		"get | Devsy Platform Provider get commands | hidden=true | flags=",
		"health | Check platform health | hidden=true | flags=",
		"list | Devsy Platform Provider list commands | hidden=true | flags=",
		"rebuild | Rebuild a workspace | hidden=false | flags=project",
		"ssh | Runs ssh on a workspace | hidden=true | flags=",
		"status | Runs status on a workspace | hidden=true | flags=",
		"stop | Runs stop on a workspace | hidden=true | flags=",
		"up | Runs up on a workspace | hidden=true | flags=",
		"update | Devsy Platform Provider update commands | hidden=true | flags=",
		"watch | Devsy Platform Provider watch commands | hidden=true | flags=",
	}
	require.Equal(t, strings.Join(want, "\n"), describeCommandTree(c))
}

func TestPlatformProviderPersistentPreRunConfig(t *testing.T) {
	cases := []struct {
		name       string
		envConfig  string
		initial    string
		wantConfig string
	}{
		{"empty config takes the env value", envConfigFile, "", envConfigFile},
		{
			"default cache config takes the env value",
			envConfigFile,
			client.DefaultCacheConfig,
			envConfigFile,
		},
		{"explicit config is kept", envConfigFile, "explicit.json", "explicit.json"},
		{"no env keeps the empty config", "", "", ""},
		{
			"no env keeps the default cache config",
			"",
			client.DefaultCacheConfig,
			client.DefaultCacheConfig,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(platform.ConfigEnv, tc.envConfig)
			t.Setenv(config.EnvUI, "")
			g := newTestGlobalFlags()
			g.Config = tc.initial
			c := NewPlatformProviderCmd(g)

			require.NoError(t, c.PersistentPreRunE(c, nil))

			require.Equal(t, tc.wantConfig, g.Config)
		})
	}
}

func TestPlatformProviderPersistentPreRunMarksAgentExecuted(t *testing.T) {
	cases := []struct {
		name        string
		ui          string
		wantMarked  bool
		annotations map[string]string
	}{
		{"ui on marks the binary command", config.BoolTrue, true, nil},
		{"ui on keeps other annotations", config.BoolTrue, true, map[string]string{"keep": "me"}},
		{"ui off leaves annotations alone", "", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(platform.ConfigEnv, "")
			t.Setenv(config.EnvUI, tc.ui)
			root := &cobra.Command{Use: config.BinaryName, Annotations: tc.annotations}
			other := &cobra.Command{Use: "other"}
			c := NewPlatformProviderCmd(newTestGlobalFlags())
			other.AddCommand(c)
			root.AddCommand(other)

			require.NoError(t, c.PersistentPreRunE(c, nil))

			require.Equal(t, tc.wantMarked, root.Annotations[agentAnnotation] == config.BoolTrue)
			require.Empty(t, other.Annotations)
			if tc.annotations != nil {
				require.Equal(t, "me", root.Annotations["keep"])
			}
		})
	}
}

func TestPlatformProviderPersistentPreRunAppliesLogLevel(t *testing.T) {
	t.Setenv(platform.ConfigEnv, "")
	t.Setenv(config.EnvUI, "")
	log.Init(log.Config{Level: log.LevelWarnName})
	g := newTestGlobalFlags()
	g.LogLevel = log.LevelDebugName
	c := NewPlatformProviderCmd(g)

	require.NoError(t, c.PersistentPreRunE(c, nil))

	require.True(t, log.DebugEnabled())
}

func TestPlatformProviderPersistentPreRunRejectsInvalidLogLevel(t *testing.T) {
	t.Setenv(platform.ConfigEnv, "")
	t.Setenv(config.EnvUI, "")
	g := newTestGlobalFlags()
	g.LogLevel = "loud"
	c := NewPlatformProviderCmd(g)

	err := c.PersistentPreRunE(c, nil)

	require.ErrorContains(t, err, `invalid log level "loud"`)
}
