package activity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProgramKeepsNoArgumentsOrAssignments(t *testing.T) {
	assert.Equal(t, "npm", Program("npm test -- --token=abc"))
	assert.Equal(t, "go", Program("/usr/local/go/bin/go build"))
	assert.Equal(t, shellProgram, Program("TOKEN=abc npm test"))
	assert.Equal(t, shellProgram, Program(`A="x secret" make`))
	assert.Equal(t, shellProgram, Program(""))
}
