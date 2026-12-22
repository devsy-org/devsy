package cmd

import (
	"strings"
	"testing"

	pkgflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	envDevsyHost    = "DEVSY_HOST"
	envDevsyProject = "DEVSY_PROJECT"
	cmdWorkspace    = "workspace"
	cmdProvider     = "provider"
	cmdList         = "list"
)

// TestOptInEnvFlags_AppliesEnvValueToFlag verifies that for each opt-in flag,
// setting the corresponding DEVSY_* env var pushes the value into the bound
// pflag at registration time, satisfying cobra's required-flag check.
func TestOptInEnvFlags_AppliesEnvValueToFlag(t *testing.T) {
	cases := []struct {
		cmdPath    string
		flagName   string
		envName    string
		want       string
		persistent bool
	}{
		{flagName: "home", envName: "DEVSY_HOME", want: "/tmp/h", persistent: true},
		{flagName: "context", envName: "DEVSY_CONTEXT", want: "ctx-a", persistent: true},
		{flagName: cmdProvider, envName: "DEVSY_PROVIDER", want: "docker", persistent: true},
		{flagName: "log-level", envName: "DEVSY_LOG_LEVEL", want: "debug", persistent: true},
		{
			flagName:   "log-format",
			envName:    "DEVSY_LOG_FORMAT",
			want:       logFormatJSON,
			persistent: true,
		},
		{
			flagName:   "result-format",
			envName:    "DEVSY_RESULT_FORMAT",
			want:       logFormatJSON,
			persistent: true,
		},
		{flagName: "no-status", envName: "DEVSY_NO_STATUS", want: "true", persistent: true},
		{
			cmdPath:  "internal agent container setup",
			flagName: "access-key",
			envName:  "DEVSY_ACCESS_KEY",
			want:     "secret",
		},
		{
			cmdPath:  "internal agent container setup",
			flagName: "platform-host",
			envName:  "DEVSY_PLATFORM_HOST",
			want:     "p.example.com",
		},
	}

	for _, tc := range cases {
		t.Run(tc.envName, func(t *testing.T) {
			t.Setenv(tc.envName, tc.want)
			rootCmd, _ := BuildRoot()
			cmd := resolveCommand(t, rootCmd, tc.cmdPath)
			fs := cmd.Flags()
			if tc.persistent {
				fs = cmd.PersistentFlags()
			}
			f := fs.Lookup(tc.flagName)
			require.NotNil(t, f, "flag --%s not found on %q", tc.flagName, tc.cmdPath)
			assert.Equal(t, tc.want, f.Value.String())
			assert.True(t, f.Changed, "Changed must be true so MarkFlagRequired passes")
			assert.Equal(
				t,
				[]string{tc.envName},
				f.Annotations[pkgflags.EnvAnnotation],
				"env var should be annotated for the help renderer",
			)
		})
	}
}

func TestOptInEnvFlags_NoEnvLeavesDefault(t *testing.T) {
	for _, name := range []string{"DEVSY_HOME", "DEVSY_CONTEXT", "DEVSY_PROVIDER", envDevsyHost, envDevsyProject} {
		t.Setenv(name, "")
	}
	rootCmd, _ := BuildRoot()
	f := rootCmd.PersistentFlags().Lookup(names.Context)
	require.NotNil(t, f)
	assert.False(t, f.Changed)
	assert.Equal(t, "", f.Value.String())
}

func resolveCommand(t *testing.T, rootCmd *cobra.Command, path string) *cobra.Command {
	t.Helper()
	if path == "" {
		return rootCmd
	}
	cur := rootCmd
	for seg := range strings.SplitSeq(path, " ") {
		var next *cobra.Command
		for _, c := range cur.Commands() {
			use := c.Use
			if i := strings.IndexByte(use, ' '); i >= 0 {
				use = use[:i]
			}
			if use == seg {
				next = c
				break
			}
		}
		require.NotNil(t, next, "segment %q not found under %q", seg, cur.Use)
		cur = next
	}
	return cur
}
