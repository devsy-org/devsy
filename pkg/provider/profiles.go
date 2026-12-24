package provider

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const machineProfilesFile = "machine-profiles.yaml"

const (
	ProfileOriginProvider = "provider"
	ProfileOriginUser     = "user"
)

var machineProfileName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

type MachineProfile struct {
	Description string            `json:"description,omitempty"`
	Options     map[string]string `json:"options,omitempty"`
}

type NamedMachineProfile struct {
	Name           string `json:"name"`
	Origin         string `json:"origin"`
	MachineProfile `json:",inline"`
}

func ValidateMachineProfile(
	config *ProviderConfig,
	name string,
	profile *MachineProfile,
) error {
	if !machineProfileName.MatchString(name) {
		return fmt.Errorf(
			"invalid machine profile name %q: use up to 32 lowercase letters, numbers or dashes",
			name,
		)
	}
	if profile == nil || len(profile.Options) == 0 {
		return fmt.Errorf("machine profile %q sets no options", name)
	}
	for _, option := range slices.Sorted(maps.Keys(profile.Options)) {
		definition, ok := config.Options[option]
		if !ok {
			return fmt.Errorf(
				"machine profile %q sets %s, which provider %s does not have",
				name, option, config.Name,
			)
		}
		if definition != nil && definition.Password {
			return fmt.Errorf(
				"machine profile %q sets %s, which is a secret and cannot be in a profile",
				name, option,
			)
		}
	}
	return nil
}

func validateMachineProfiles(config *ProviderConfig) error {
	for _, name := range slices.Sorted(maps.Keys(config.MachineProfiles)) {
		if err := ValidateMachineProfile(config, name, config.MachineProfiles[name]); err != nil {
			return err
		}
	}
	return nil
}

func machineProfilesPath(context, providerName string) (string, error) {
	dir, err := GetProviderDir(context, providerName)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, machineProfilesFile), nil
}

func LoadUserMachineProfiles(context, providerName string) (map[string]*MachineProfile, error) {
	path, err := machineProfilesPath(context, providerName)
	if err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(path) // #nosec G304 -- path is inside the devsy home
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]*MachineProfile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read machine profiles: %w", err)
	}
	profiles := map[string]*MachineProfile{}
	if err := yaml.Unmarshal(payload, &profiles); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return profiles, nil
}

func SaveUserMachineProfiles(
	context, providerName string,
	profiles map[string]*MachineProfile,
) error {
	path, err := machineProfilesPath(context, providerName)
	if err != nil {
		return err
	}
	payload, err := yaml.Marshal(profiles)
	if err != nil {
		return fmt.Errorf("encode machine profiles: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create provider directory: %w", err)
	}
	return WriteFileAtomic(path, payload, 0o600)
}

func ListMachineProfiles(context string, config *ProviderConfig) ([]NamedMachineProfile, error) {
	profiles, err := machineProfiles(context, config)
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		profiles[i].Options = maps.Clone(profiles[i].Options)
		maps.DeleteFunc(profiles[i].Options, func(option, _ string) bool {
			definition := config.Options[option]
			return definition != nil && definition.Password
		})
	}
	return profiles, nil
}

func machineProfiles(context string, config *ProviderConfig) ([]NamedMachineProfile, error) {
	user, err := LoadUserMachineProfiles(context, config.Name)
	if err != nil {
		return nil, err
	}
	merged := map[string]NamedMachineProfile{}
	add := func(origin string, profiles map[string]*MachineProfile) {
		for name, profile := range profiles {
			if profile != nil {
				merged[name] = NamedMachineProfile{
					Name: name, Origin: origin, MachineProfile: *profile,
				}
			}
		}
	}
	add(ProfileOriginProvider, config.MachineProfiles)
	add(ProfileOriginUser, user)

	list := make([]NamedMachineProfile, 0, len(merged))
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		list = append(list, merged[name])
	}
	return list, nil
}

func ApplyMachineProfile(
	context string,
	config *ProviderConfig,
	name string,
	explicit []string,
) ([]string, error) {
	profiles, err := machineProfiles(context, config)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		names = append(names, profile.Name)
		if profile.Name != name {
			continue
		}
		if err := ValidateMachineProfile(config, name, &profile.MachineProfile); err != nil {
			return nil, err
		}
		options := make([]string, 0, len(profile.Options)+len(explicit))
		for _, key := range slices.Sorted(maps.Keys(profile.Options)) {
			options = append(options, key+"="+profile.Options[key])
		}
		return append(options, explicit...), nil
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("provider %s has no machine profiles", config.Name)
	}
	return nil, fmt.Errorf(
		"provider %s has no machine profile %q, choose one of: %s",
		config.Name, name, strings.Join(names, ", "),
	)
}
