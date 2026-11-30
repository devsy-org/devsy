package config

// MergeExtendsConfigs merges already-decoded configs without resolving references.
// The caller gives up ownership of child.
func MergeExtendsConfigs(parent, child *DevContainerConfig) *DevContainerConfig {
	return mergeExtendsConfigs(parent, child)
}

// MigrateLegacyFields applies the parser's legacy field migration in memory.
func MigrateLegacyFields(conf *DevContainerConfig) (*DevContainerConfig, error) {
	return replaceLegacy(conf)
}
