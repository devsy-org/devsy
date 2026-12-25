//go:build race

package redact

// The race detector slows the stream sweeps by about twenty times, so the
// sweeps that grow with input size or cut count take a smaller sample there.
// raceScale divides the sizes of the memory tests and the random sweeps,
// raceLineStep keeps every raceLineStep-th line of a cap sweep, raceCutStep
// every raceCutStep-th cut of a tail sweep. Every cut next to a limit stays.
// raceValueStep keeps every raceValueStep-th registered value of the probe
// sweep, and the sweep runs one mask size.
const (
	raceEnabled  = true
	raceScale    = 4
	raceLineStep = 32
	raceCutStep  = 4

	raceValueStep = 8
)
