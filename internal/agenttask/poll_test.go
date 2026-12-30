package agenttask

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithinCountsNegativeOffsetsFromTheEnd(t *testing.T) {
	assert.Equal(t, int64(6), within(-4, 10))
	assert.Equal(t, int64(0), within(-20, 10))
	assert.Equal(t, int64(7), within(7, 10))
	assert.Equal(t, int64(0), within(11, 10))
}
