package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLastOutputKeepsTheLastLines(t *testing.T) {
	assert.Equal(t, "two\nthree\n", lastOutput("one\ntwo\nthree\n", 2))
	assert.Equal(t, "three", lastOutput("one\ntwo\nthree", 1))
	assert.Equal(t, "one\n", lastOutput("one\n", 5))
	assert.Empty(t, lastOutput("", 5))
}
