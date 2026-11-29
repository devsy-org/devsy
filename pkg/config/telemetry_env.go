package config

import (
	"os"
	"strings"
)

// EnvDoNotTrack is the community opt-out signal (consoledonottrack.com). It
// turns analytics off next to EnvDisableTelemetry.
const EnvDoNotTrack = "DO_NOT_TRACK"

// DoNotTrack reports DO_NOT_TRACK set to 1 or true in any letter case.
func DoNotTrack() bool {
	value := os.Getenv(EnvDoNotTrack)
	return value == "1" || strings.EqualFold(value, BoolTrue)
}

// TelemetryDisabledByEnv reports an analytics opt-out set in the environment.
func TelemetryDisabledByEnv() bool {
	return os.Getenv(EnvDisableTelemetry) == BoolTrue || DoNotTrack()
}
