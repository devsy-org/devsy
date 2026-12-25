package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

type testCaseMergeContextOption struct {
	description string
	in          *ContextConfig
	environ     []string
	expected    *ContextConfig
}

func TestSnapshotRegistryOption_DefaultsEmpty(t *testing.T) {
	c := &Config{
		Contexts:       map[string]*ContextConfig{DefaultContext: {}},
		DefaultContext: DefaultContext,
	}
	require.Equal(t, "", c.ContextOption(ContextOptionSnapshotRegistry))
}

func TestSnapshotRegistryOption_Registered(t *testing.T) {
	found := false
	for _, opt := range ContextOptions {
		if opt.Name == ContextOptionSnapshotRegistry {
			found = true
		}
	}
	require.True(t, found, "SNAPSHOT_REGISTRY must be a registered context option")
}

func TestLogLevelOption_DefaultAndEnum(t *testing.T) {
	c := &Config{
		Contexts:       map[string]*ContextConfig{DefaultContext: {}},
		DefaultContext: DefaultContext,
	}
	require.Equal(t, "warn", c.ContextOption(ContextOptionLogLevel))

	for _, option := range ContextOptions {
		if option.Name == ContextOptionLogLevel {
			require.Equal(t, []string{
				"error", "warn", "info", "debug", "trace",
			}, option.Enum)
			return
		}
	}
	t.Fatal("LOG_LEVEL must be a registered context option")
}

func TestWSLgOptionsDefaultOff(t *testing.T) {
	c := &Config{Contexts: map[string]*ContextConfig{"default": {}}, DefaultContext: "default"}
	require.False(t, c.ContextOptionBool(ContextOptionWSLgEnabled))
	require.Empty(t, c.ContextOption(ContextOptionWSLgDistro))
	require.Empty(t, c.ContextOption(ContextOptionWSLgUser))
}
