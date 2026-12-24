package clientimplementation

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithProviderOutput(t *testing.T) {
	failed := errors.New("exit status 1")

	err := withProviderOutput(
		failed,
		`{"level":"error","msg":"create failed","error":"quota exceeded"}
plain detail`,
		failureMasker(nil, nil),
	)
	assert.ErrorIs(t, err, failed)
	assert.EqualError(
		t,
		err,
		"exit status 1\nprovider output:\ncreate failed: quota exceeded\nplain detail",
	)

	assert.Equal(t, failed, withProviderOutput(failed, "\n", failureMasker(nil, nil)))
}

func TestWithProviderOutputMasksSecrets(t *testing.T) {
	masker := failureMasker(
		[]string{"CLOUD_KEY=hunter2value"},
		[]string{"CLOUD_KEY=hunter2value", "API_TOKEN=tok-abc123", "REGION=us-east-1"},
	)

	err := withProviderOutput(errors.New("exit status 1"), strings.Join([]string{
		"key hunter2value in us-east-1",
		`{"level":"error","msg":"denied for tok-abc123"}`,
		"Authorization: Bearer zzz.yyy.xxx",
		"password=swordfish",
		"clone https://user:pa55@example.com/repo failed",
	}, "\n"), masker)

	for _, secret := range []string{"hunter2value", "tok-abc123", "zzz.yyy.xxx", "swordfish", "pa55"} {
		assert.NotContains(t, err.Error(), secret)
	}
	assert.Contains(t, err.Error(), "us-east-1")
}
