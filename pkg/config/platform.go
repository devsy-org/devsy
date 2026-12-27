package config

import "os"

// IsPlatformRunner reports whether the CLI runs inside a Platform runner pod; the new env var wins when set.
func IsPlatformRunner() bool {
	return boolEnvWithLegacy(EnvPlatformRunner, EnvPlatformRunnerLegacy)
}

func boolEnvWithLegacy(name, legacyName string) bool {
	if value := os.Getenv(name); value != "" {
		return value == BoolTrue
	}
	return os.Getenv(legacyName) == BoolTrue
}
