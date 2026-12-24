package cmd

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	startupSamples       = 5
	maxPackageInitMillis = 15.0
)

func packageInitMillis(t *testing.T) map[string]float64 {
	t.Helper()
	child := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // reruns this test binary
	child.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	output, err := child.CombinedOutput()
	require.NoError(t, err, string(output))

	times := map[string]float64{}
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "init" {
			continue
		}
		millis, err := strconv.ParseFloat(fields[4], 64)
		require.NoError(t, err, line)
		times[fields[1]] = millis
	}
	require.NotEmpty(t, times, string(output))
	return times
}

func TestNoPackageSlowsDownStartup(t *testing.T) {
	fastest := packageInitMillis(t)
	for range startupSamples - 1 {
		for name, millis := range packageInitMillis(t) {
			fastest[name] = min(fastest[name], millis)
		}
	}

	for name, millis := range fastest {
		assert.LessOrEqual(t, millis, maxPackageInitMillis*raceSlowdown,
			"%s takes too long to initialize, which delays every devsy command", name)
	}
}
