package ssh

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReplaceForwardAgentOnlyInOwnBlock(t *testing.T) {
	lines := strings.Split(`# Devsy Start a.devsy
Host a.devsy
  ForwardAgent yes
# Devsy End a.devsy
# Devsy Start b.devsy
Host b.devsy
  ForwardAgent yes
# Devsy End b.devsy`, "\n")

	assert.True(t, replaceForwardAgent(lines, "a.devsy", "no"))
	assert.Equal(t, "  ForwardAgent no", lines[2])
	assert.Equal(t, "  ForwardAgent yes", lines[6])
	assert.False(t, replaceForwardAgent(lines, "a.devsy", "no"))
}
