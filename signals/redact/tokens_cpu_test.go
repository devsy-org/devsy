//go:build !race

package redact

import (
	"strings"
	"testing"
)

// TestTokenScannerWorkIsLinear compares CPU time at two sizes, not wall time,
// through scanTokens, the entry the text rules call.
//
//nolint:paralleltest // CPU-time measurement is per process
func TestTokenScannerWorkIsLinear(t *testing.T) {
	const small, big = 1 << 20, 4 << 20
	shapes := map[string]string{
		"github prefixes": "ghp_" + strings.Repeat("a", 35) + " ",
		"jwt starts":      "eyJabcdefg.eyJabcdefg",
		"pem begins":      "-----BEGIN PRIVATE KEY----- ",
		"pem ends":        "-----END PRIVATE KEY----- ",
		"bearer words":    "bearer: ",
		"dashes":          "-",
		"jwt dashes":      "eyJ-",
	}
	for name, unit := range shapes {
		inputs := map[int]string{small: fillTo(unit, small), big: fillTo(unit, big)}
		requireLinearWork(t, scalingCheck{
			name: name, small: small, big: big, measure: cpuTimer(t),
		}, func(size int) { _ = scanTokens(inputs[size]) })
	}
}

// FindTokens takes CPU time linear in the text on 4 MiB and 16 MiB of text
// that nearly matches each shape.
//
//nolint:paralleltest // CPU-time measurement is per process
func TestFindTokensWorkIsLinear(t *testing.T) {
	const small, big = 4 << 20, 16 << 20
	shapes := map[string]string{
		"github near miss": "ghp_" + strings.Repeat("a", 35) + " ",
		"pat near miss":    "github_pat_" + strings.Repeat("a", 21) + " ",
		"jwt near miss":    "eyJabcdefg.eyJabcdefg",
		"aws near miss":    "AKIA" + strings.Repeat("Q", 15) + " ",
		"pem near miss":    "-----BEGIN PRIVATE KEY----- ",
		"pem ends":         "-----END PRIVATE KEY----- ",
		"dash run":         "-",
		"jwt dashes":       "eyJ-",
	}
	for name, unit := range shapes {
		inputs := map[int]string{small: fillTo(unit, small), big: fillTo(unit, big)}
		requireLinearWork(t, scalingCheck{
			name: name, small: small, big: big, measure: cpuTimer(t),
		}, func(size int) { _ = FindTokens(inputs[size]) })
	}
}
