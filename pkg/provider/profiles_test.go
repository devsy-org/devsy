package provider

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	typeKey      = "TYPE"
	smallProfile = "small"
)

func profileTestConfig() *ProviderConfig {
	return &ProviderConfig{
		Name: "cloud",
		Options: map[string]*types.Option{
			typeKey: {},
			"DISK":  {},
		},
		MachineProfiles: map[string]*MachineProfile{
			smallProfile: {Options: map[string]string{typeKey: "s1"}},
			"large":      {Options: map[string]string{typeKey: "l1", "DISK": "200"}},
		},
	}
}

func TestListMachineProfilesUserOverridesProvider(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	require.NoError(t, SaveUserMachineProfiles("default", "cloud", map[string]*MachineProfile{
		smallProfile: {Options: map[string]string{typeKey: "mine"}},
		"gpu":        {Options: map[string]string{typeKey: "g1"}},
	}))

	profiles, err := ListMachineProfiles("default", profileTestConfig())
	require.NoError(t, err)

	got := map[string]string{}
	for _, profile := range profiles {
		got[profile.Name] = profile.Origin + ":" + profile.Options[typeKey]
	}
	assert.Equal(t, map[string]string{
		"gpu":        "user:g1",
		"large":      "provider:l1",
		smallProfile: "user:mine",
	}, got)
}

func TestApplyMachineProfile(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())

	options, err := ApplyMachineProfile(
		"default", profileTestConfig(), "large", []string{"DISK=500"},
	)
	require.NoError(t, err)
	assert.Equal(t, []string{"DISK=200", "TYPE=l1", "DISK=500"}, options)

	_, err = ApplyMachineProfile("default", profileTestConfig(), "huge", nil)
	assert.ErrorContains(t, err, "choose one of: large, small")

	_, err = ApplyMachineProfile("default", &ProviderConfig{Name: "bare"}, smallProfile, nil)
	assert.ErrorContains(t, err, "has no machine profiles")
}

func TestApplyMachineProfileRejectsRemovedOption(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	require.NoError(t, SaveUserMachineProfiles("default", "cloud", map[string]*MachineProfile{
		"old": {Options: map[string]string{"GONE": "1"}},
	}))

	_, err := ApplyMachineProfile("default", profileTestConfig(), "old", nil)
	assert.ErrorContains(t, err, "does not have")
}

func TestValidateMachineProfiles(t *testing.T) {
	for name, profiles := range map[string]map[string]*MachineProfile{
		"unknown option": {smallProfile: {Options: map[string]string{"NOPE": "1"}}},
		"no options":     {smallProfile: {}},
		"nil profile":    {smallProfile: nil},
		"bad name":       {"Big One": {Options: map[string]string{typeKey: "1"}}},
	} {
		t.Run(name, func(t *testing.T) {
			providerConfig := profileTestConfig()
			providerConfig.MachineProfiles = profiles
			assert.Error(t, validateMachineProfiles(providerConfig))
		})
	}
	assert.NoError(t, validateMachineProfiles(profileTestConfig()))
}

func TestMachineProfilesNeverExposeSecrets(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	providerConfig := profileTestConfig()
	providerConfig.Options["TOKEN"] = &types.Option{Password: true}
	require.NoError(t, SaveUserMachineProfiles("default", "cloud", map[string]*MachineProfile{
		"old": {Options: map[string]string{"TOKEN": "hidden", typeKey: "s1"}},
	}))

	profiles, err := ListMachineProfiles("default", providerConfig)
	require.NoError(t, err)
	for _, profile := range profiles {
		assert.NotContains(t, profile.Options, "TOKEN")
	}

	_, err = ApplyMachineProfile("default", providerConfig, "old", nil)
	assert.ErrorContains(t, err, "secret")
}
