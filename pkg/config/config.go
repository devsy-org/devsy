package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/gofrs/flock"
	"sigs.k8s.io/yaml"
)

const CurrentSchemaVersion = 1

type Config struct {
	SchemaVersion int `json:"schemaVersion,omitempty" yaml:"schemaVersion,omitempty"`

	// DefaultContext is the default context to use. Defaults to "default"
	DefaultContext string `json:"defaultContext,omitempty"`

	// Contexts holds the config contexts
	Contexts map[string]*ContextConfig `json:"contexts,omitempty"`

	// Origin holds the path where this config was loaded from
	Origin string `json:"-"`

	// OriginalContext is the original default context
	OriginalContext string `json:"-"`
}

type ContextConfig struct {
	// DefaultProvider is the default provider to use
	DefaultProvider string `json:"defaultProvider,omitempty"`

	// DefaultIDE holds default ide configuration
	DefaultIDE string `json:"defaultIde,omitempty"`

	// Options are additional context options
	Options map[string]OptionValue `json:"options,omitempty"`

	// IDEs holds the ide configuration
	IDEs map[string]*IDEConfig `json:"ides,omitempty"`

	// Providers holds the provider configuration
	Providers map[string]*ProviderConfig `json:"providers,omitempty"`

	// Secrets are names of stored secrets bound to this context, injected on `up`. Names only, no values.
	Secrets []string `json:"secrets,omitempty"`

	// EnvVars are names of stored non-sensitive environment variables bound to
	// this context, injected on `up`. Names only, no values.
	EnvVars []string `json:"envVars,omitempty"`

	// OriginalProvider is the original default provider
	OriginalProvider string `json:"-"`

	// OriginalProviderSet records that a transient provider override was applied,
	// including when the original provider was empty.
	OriginalProviderSet bool `json:"-"`
}

type ContextOption struct {
	// Name of the context option
	Name string `json:"name,omitempty"`

	// Description is the description of the context option
	Description string `json:"description,omitempty"`

	// Default is the default value of the context option
	Default string `json:"default,omitempty"`

	// Enum of the allowed values
	Enum []string `json:"enum,omitempty"`
}

type IDEConfig struct {
	// Options are additional ide options
	Options map[string]OptionValue `json:"options,omitempty"`
}

type ProviderConfig struct {
	// Initialized holds if the provider was initialized correctly.
	Initialized bool `json:"initialized,omitempty"`

	// InitAttempted holds if an initialization attempt has been started, used
	// with the provider's init lock (see pkg/provider) to tell "never
	// initialized" apart from "attempted but didn't finish" when Initialized
	// is false.
	InitAttempted bool `json:"initAttempted,omitempty"`

	// InitError holds the truncated error from the last failed initialization
	// attempt. Empty on success, if never run, or if abandoned by a crashed
	// process.
	InitError string `json:"initError,omitempty"`

	// SingleMachine signals Devsy if a single machine should be used for this provider.
	SingleMachine bool `json:"singleMachine,omitempty"`

	// Options are the configured provider options
	Options map[string]OptionValue `json:"options,omitempty"`

	RetainedOptions map[string]OptionValue `json:"retainedOptions,omitempty"`
	RetainedSource  string                 `json:"retainedSource,omitempty"`

	// DynamicOptions are the unresolved dynamic provider options
	DynamicOptions OptionDefinitions `json:"dynamicOptions,omitempty"`

	// CreationTimestamp is the timestamp when this provider was added
	CreationTimestamp types.Time `json:"creationTimestamp"`
}

type OptionDefinitions = map[string]*types.Option

type OptionValue struct {
	// Value is the value of the option
	Value string `json:"value,omitempty"`

	// UserProvided signals that this value was user provided
	UserProvided bool `json:"userProvided,omitempty"`

	// Filled is the time when this value was filled
	Filled *types.Time `json:"filled,omitempty"`

	// Children are the child options
	Children []string `json:"children,omitempty"`
}

func (c *Config) Current() *ContextConfig {
	return c.Contexts[c.DefaultContext]
}

func (c *Config) ProviderOptions(provider string) map[string]OptionValue {
	return c.Current().ProviderOptions(provider)
}

func (c *Config) DynamicProviderOptionDefinitions(provider string) OptionDefinitions {
	return c.Current().DynamicProviderOptionDefinitions(provider)
}

func (c *Config) IDEOptions(ide string) map[string]OptionValue {
	return c.Current().IDEOptions(ide)
}

func HostCredentialsDisabled() bool {
	return os.Getenv(EnvNoHostCredentials) == BoolTrue
}

func (c *Config) ContextOption(option string) string {
	if HostCredentialsDisabled() &&
		slices.Contains(HostCredentialOptions, option) {
		return BoolFalse
	}

	if v, ok := c.contextOptionValue(option); ok {
		return v
	}

	for _, contextOption := range ContextOptions {
		if contextOption.Name == option {
			if contextOption.Default != "" {
				return contextOption.Default
			}

			break
		}
	}

	return ""
}

// ContextOptionBool reports whether the given context option is set to true.
func (c *Config) ContextOptionBool(option string) bool {
	return c.ContextOption(option) == BoolTrue
}

func (c *Config) contextOptionValue(option string) (string, bool) {
	if c.Contexts == nil {
		return "", false
	}
	if _, ok := c.Contexts[c.DefaultContext]; !ok || c.Current().Options == nil {
		return "", false
	}
	if v, ok := c.Current().Options[option]; ok && v.Value != "" {
		return v.Value, true
	}
	return "", false
}

func (c *ContextConfig) IsSingleMachine(provider string) bool {
	if c.Providers == nil || c.Providers[provider] == nil {
		return false
	}
	return c.Providers[provider].SingleMachine
}

func (c *ContextConfig) IDEOptions(ide string) map[string]OptionValue {
	retOptions := map[string]OptionValue{}
	if c.IDEs == nil || c.IDEs[ide] == nil {
		return retOptions
	}

	maps.Copy(retOptions, c.IDEs[ide].Options)
	return retOptions
}

func (c *ContextConfig) ProviderOptions(provider string) map[string]OptionValue {
	retOptions := map[string]OptionValue{}
	if c.Providers == nil || c.Providers[provider] == nil {
		return retOptions
	}

	maps.Copy(retOptions, c.Providers[provider].Options)
	return retOptions
}

func (c *ContextConfig) DynamicProviderOptionDefinitions(provider string) OptionDefinitions {
	retOptions := OptionDefinitions{}
	if c.Providers == nil || c.Providers[provider] == nil {
		return retOptions
	}

	maps.Copy(retOptions, c.Providers[provider].DynamicOptions)
	return retOptions
}

var ConfigFile = "config.yaml"

const DefaultContext = "default"

func CloneConfig(config *Config) *Config {
	out, _ := json.Marshal(config)
	ret := &Config{}
	err := json.Unmarshal(out, ret)
	if err != nil {
		panic(fmt.Errorf("failed to unmarshal config: %w", err))
	}
	for ctxName, ctx := range ret.Contexts {
		if ctx.Providers == nil {
			ctx.Providers = map[string]*ProviderConfig{}
		}
		if ctx.IDEs == nil {
			ctx.IDEs = map[string]*IDEConfig{}
		}
		ctx.OriginalProvider = config.Contexts[ctxName].OriginalProvider
		ctx.OriginalProviderSet = config.Contexts[ctxName].OriginalProviderSet
	}
	ret.Origin = config.Origin
	ret.OriginalContext = config.OriginalContext
	return ret
}

func LoadConfig(contextOverride string, providerOverride string) (*Config, error) {
	return LoadConfigWithPathManager(DefaultPathManager(), contextOverride, providerOverride)
}

// LoadConfigWithPathManager loads a config snapshot. Path-resolution effects follow
// pm's policy; use NewReadOnlyPathManager to avoid creating roots during loading.
func LoadConfigWithPathManager(
	pm PathManager,
	contextOverride, providerOverride string,
) (*Config, error) {
	return loadConfigWithReader(pm, contextOverride, providerOverride, os.ReadFile)
}

func loadConfigWithReader(
	pm PathManager,
	contextOverride, providerOverride string,
	read func(string) ([]byte, error),
) (*Config, error) {
	if pm == nil {
		return nil, fmt.Errorf("load config: path manager is required")
	}
	configOrigin, err := pm.ConfigFilePath()
	if err != nil {
		return nil, err
	}

	configBytes, err := read(configOrigin)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read config: %w", err)
		}

		return newMissingConfig(configOrigin, contextOverride, providerOverride), nil
	}

	config := &Config{}
	err = yaml.Unmarshal(configBytes, config)
	if err != nil {
		return nil, err
	}

	normalizeConfig(config, contextOverride, providerOverride)
	config.Origin = configOrigin

	return config, nil
}

func newMissingConfig(configOrigin, contextOverride, providerOverride string) *Config {
	context := contextOverride
	if context == "" {
		context = DefaultContext
	}

	return &Config{
		SchemaVersion:  CurrentSchemaVersion,
		DefaultContext: context,
		Contexts: map[string]*ContextConfig{
			context: {
				DefaultProvider: providerOverride,
				Providers:       map[string]*ProviderConfig{},
				IDEs:            map[string]*IDEConfig{},
				Options:         map[string]OptionValue{},
			},
		},
		Origin: configOrigin,
	}
}

func normalizeConfig(config *Config, contextOverride, providerOverride string) {
	if config.SchemaVersion == 0 {
		config.SchemaVersion = CurrentSchemaVersion
	}
	if contextOverride != "" {
		config.OriginalContext = config.DefaultContext
		config.DefaultContext = contextOverride
	} else if config.DefaultContext == "" {
		config.DefaultContext = DefaultContext
	}
	if config.Contexts == nil {
		config.Contexts = map[string]*ContextConfig{}
	}
	if config.Contexts[config.DefaultContext] == nil {
		config.Contexts[config.DefaultContext] = &ContextConfig{}
	}

	ctx := config.Contexts[config.DefaultContext]
	ensureContextMaps(ctx)
	if providerOverride != "" {
		ctx.OriginalProvider = ctx.DefaultProvider
		ctx.OriginalProviderSet = true
		ctx.DefaultProvider = providerOverride
	}
}

func ensureContextMaps(ctx *ContextConfig) {
	if ctx.Options == nil {
		ctx.Options = map[string]OptionValue{}
	}
	if ctx.Providers == nil {
		ctx.Providers = map[string]*ProviderConfig{}
	}
	if ctx.IDEs == nil {
		ctx.IDEs = map[string]*IDEConfig{}
	}
}

func SaveConfig(config *Config) error {
	configOrigin, err := getConfigMutationPath()
	if err != nil {
		return err
	}

	config = CloneConfig(config)
	selectedContext := config.DefaultContext
	if selected := config.Contexts[selectedContext]; selected != nil &&
		selected.OriginalProviderSet {
		selected.DefaultProvider = selected.OriginalProvider
		selected.OriginalProvider = ""
		selected.OriginalProviderSet = false
	}
	if config.OriginalContext != "" {
		config.DefaultContext = config.OriginalContext
	}

	out, err := yaml.Marshal(config)
	if err != nil {
		return err
	}

	err = os.MkdirAll(filepath.Dir(configOrigin), 0o700)
	if err != nil {
		return err
	}

	return writeConfigAtomic(configOrigin, out)
}

// UpdateConfig runs a read/modify/write cycle on config.yaml under LockConfig:
// the config is loaded after the lock is acquired and saved before it is
// released, so concurrent mutations cannot lose each other's changes.
func UpdateConfig(contextOverride, providerOverride string, mutate func(*Config) error) error {
	unlock, err := LockConfig()
	if err != nil {
		return err
	}
	defer unlock()
	devsyConfig, err := LoadConfig(contextOverride, providerOverride)
	if err != nil {
		return err
	}
	if err := mutate(devsyConfig); err != nil {
		return err
	}
	return SaveConfig(devsyConfig)
}

// LockConfig serializes read/modify/write mutations to config.yaml across
// processes. Callers must acquire it before loading the config and hold it
// until every related persistent operation is complete.
func LockConfig() (func(), error) {
	return lockConfigWithDeletionTarget("")
}

// LockConfigForContextDeletion permits recovery only for the explicitly named
// pending deletion. Every other mutation remains fenced under the same lock.
func LockConfigForContextDeletion(target string) (func(), error) {
	return lockConfigWithDeletionTarget(target)
}

func lockConfigWithDeletionTarget(target string) (func(), error) {
	configPath, err := getConfigMutationPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(configPath + ".lock")
	if err := lock.Lock(); err != nil {
		return nil, fmt.Errorf("lock config %q: %w", configPath+".lock", err)
	}
	intent, intentErr := ReadContextDeletionIntent()
	if intentErr != nil {
		_ = lock.Unlock()
		return nil, intentErr
	}
	if intent != nil && (target == "" || target != intent.Context) {
		_ = lock.Unlock()
		return nil, &ContextDeletionPendingError{Context: intent.Context}
	}
	return func() { _ = lock.Unlock() }, nil
}

// getConfigMutationPath resolves the configured config file to the path that
// will actually be replaced by an atomic save. A dangling configured symlink
// must fail rather than being replaced by a regular file.
func getConfigMutationPath() (string, error) {
	return getConfigMutationPathWithPathManager(DefaultPathManager())
}

func getConfigMutationPathWithPathManager(pm PathManager) (string, error) {
	configPath, err := pm.ConfigFilePath()
	if err != nil {
		return "", err
	}

	info, err := os.Lstat(configPath)
	switch {
	case err == nil && info.Mode()&os.ModeSymlink != 0:
		resolved, resolveErr := filepath.EvalSymlinks(configPath)
		if resolveErr != nil {
			return "", fmt.Errorf("resolve config symlink %q: %w", configPath, resolveErr)
		}
		return resolved, nil
	case err == nil:
		return configPath, nil
	case os.IsNotExist(err):
		return configPath, nil
	default:
		return "", err
	}
}

func writeConfigAtomic(configOrigin string, data []byte) error {
	dir := filepath.Dir(configOrigin)
	tmpName, err := createTempConfig(dir, filepath.Base(configOrigin), data)
	if err != nil {
		return err
	}
	return replaceConfig(tmpName, configOrigin, dir)
}

func createTempConfig(dir, base string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(dir, base+".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		_ = tmp.Close()
		if !success {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	success = true
	return tmpName, nil
}

func replaceConfig(tmpName, configOrigin, dir string) error {
	defer func() { _ = os.Remove(tmpName) }()
	if err := os.Rename(tmpName, configOrigin); err != nil {
		return err
	}
	// #nosec G304 -- dir is derived from the managed config path.
	if dirFile, err := os.Open(dir); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}

func ParseTimeOption(cfg *Config, opt string) time.Duration {
	timeout, err := strconv.ParseInt(cfg.ContextOption(opt), 10, 64)
	if err != nil {
		timeout = 20
	}
	return time.Duration(timeout) * time.Second
}
