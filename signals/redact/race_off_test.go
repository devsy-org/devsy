//go:build !race

package redact

// See race_on_test.go. Without the race detector the sweeps are whole.
const (
	raceEnabled  = false
	raceScale    = 1
	raceLineStep = 1
	raceCutStep  = 1

	raceValueStep = 1
)
