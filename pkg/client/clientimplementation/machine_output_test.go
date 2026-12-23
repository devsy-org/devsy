package clientimplementation

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithProviderOutput(t *testing.T) {
	failed := errors.New("exit status 1")

	err := withProviderOutput(
		failed,
		`{"level":"error","msg":"create failed","error":"quota exceeded"}
plain detail`,
	)
	assert.ErrorIs(t, err, failed)
	assert.EqualError(
		t,
		err,
		"exit status 1\nprovider output:\ncreate failed: quota exceeded\nplain detail",
	)

	assert.Equal(t, failed, withProviderOutput(failed, "\n"))
}
