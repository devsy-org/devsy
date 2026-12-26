package poolconfig

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestShortTTLShortensDefaultTimeouts(t *testing.T) {
	pool := &Pool{}
	pool.Spec.Lifecycle.TTL.Duration = 5 * time.Minute
	pool.ApplyDefaults()
	lifecycle := pool.Spec.Lifecycle
	assert.Equal(t, 5*time.Minute, lifecycle.JobTimeout.Duration)
	assert.Equal(t, 5*time.Minute, lifecycle.IdleTimeout.Duration)
	assert.Equal(t, 5*time.Minute, lifecycle.SpawnTimeout.Duration)
}
