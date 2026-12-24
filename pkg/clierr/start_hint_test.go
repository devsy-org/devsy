package clierr

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStartHint(t *testing.T) {
	for name, test := range map[string]struct {
		message string
		want    string
	}{
		"full disk":         {"pull image a: write /x: no space left on device", "disk space"},
		"sign in":           {"retrieve image a: unexpected status code 401 Unauthorized", "docker login"},
		"missing feature":   {"fetch features: DENIED: requested access", "docker login"},
		"network":           {"retrieve image a: dial tcp: no such host", "network connection"},
		"script network":    {"postCreateCommand failed: dial tcp: connection refused", ""},
		"unrelated failure": {"exit status 3", ""},
	} {
		t.Run(name, func(t *testing.T) {
			hint := Classify(errors.New(test.message)).Hint
			if test.want == "" {
				assert.Empty(t, hint)
				return
			}
			assert.Contains(t, hint, test.want)
		})
	}
}

func TestRecoverableBuildFailureCarriesAStartHint(t *testing.T) {
	err := Recoverable(errors.New("retrieve image a: 401 Unauthorized"))

	assert.Contains(t, Classify(err).Hint, "docker login")
}
