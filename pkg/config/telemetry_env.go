package config

import "os"

// EnvDoNotTrack is the community opt-out signal (consoledonottrack.com). It
// turns analytics off next to EnvDisableTelemetry.
const EnvDoNotTrack = "DO_NOT_TRACK"

// DoNotTrack reports DO_NOT_TRACK set to 1 or true.
func DoNotTrack() bool {
	switch os.Getenv(EnvDoNotTrack) {
	case "1", BoolTrue:
		return true
	}
	return false
}

// TelemetryDisabledByEnv reports an analytics opt-out set in the environment.
func TelemetryDisabledByEnv() bool {
	return os.Getenv(EnvDisableTelemetry) == BoolTrue || DoNotTrack()
}
