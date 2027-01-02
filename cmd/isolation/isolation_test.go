package isolation

import (
	"testing"

	"github.com/devsy-org/devsy/internal/isolation"
	"github.com/stretchr/testify/assert"
)

func TestReport(t *testing.T) {
	ready := []isolation.Candidate{{Provider: "msb", Runtime: "microsandbox", Initialized: true}}

	blocked := newReport(isolation.Host{Reason: "no kvm"}, ready)
	assert.False(t, blocked.Strong)
	assert.Contains(t, blocked.message(), "cannot run microVMs: no kvm")

	good := newReport(isolation.Host{Ready: true}, ready)
	assert.True(t, good.Strong)
	assert.Contains(t, good.message(), "--isolation strong")

	empty := newReport(isolation.Host{Ready: true}, nil)
	assert.False(t, empty.Strong)
	assert.Contains(t, empty.message(), "devsy provider add microsandbox")
}
