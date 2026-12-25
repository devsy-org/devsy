package ci

import (
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	"github.com/stretchr/testify/assert"
)

func TestCIWaitsForPostStartSoThatItsFailureFailsTheRun(t *testing.T) {
	cmd := &CICmd{}

	cmd.waitForStartCommands()

	assert.Equal(t, string(setup.PhasePostStart), cmd.WaitFor)
}
