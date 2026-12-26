package clientimplementation

import (
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReportedErrorTakesTheClassifiedChildError(t *testing.T) {
	output := `{"kind":"error","outcome":"error","code":"docker_daemon_unreachable",` +
		`"message":"Docker daemon is unavailable.","hint":"Start it."}` + "\n" +
		`{"kind":"error","outcome":"error","code":"UNKNOWN","message":"exit status 1"}` + "\n"

	var classified *clierr.CLIError
	require.ErrorAs(t, reportedError(output), &classified)

	assert.Equal(t, clierr.CodeDockerDaemonUnreachable, classified.Code)
	assert.Equal(t, "Docker daemon is unavailable.", classified.Message)
	assert.Equal(t, "Start it.", classified.Hint)
}

func TestReportedErrorIgnoresUnclassifiedOutput(t *testing.T) {
	assert.NoError(t, reportedError("plain failure\n"))
	assert.NoError(t, reportedError(`{"kind":"error","code":"UNKNOWN","message":"exit status 1"}`))
}
