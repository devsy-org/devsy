package devcontainer

import (
	"testing"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
)

func TestAddTelemetryEnvPassesTheOptOutToTheWorkspace(t *testing.T) {
	tests := map[string]struct {
		disable, doNotTrack string
		want                map[string]string
	}{
		"disable flag": {
			disable: pkgconfig.BoolTrue,
			want:    map[string]string{pkgconfig.EnvDisableTelemetry: pkgconfig.BoolTrue},
		},
		"do not track": {
			doNotTrack: "1",
			want:       map[string]string{pkgconfig.EnvDoNotTrack: "1"},
		},
		"do not track true is passed as one": {
			doNotTrack: pkgconfig.BoolTrue,
			want:       map[string]string{pkgconfig.EnvDoNotTrack: "1"},
		},
		"do not track upper case is passed as one": {
			doNotTrack: "TRUE",
			want:       map[string]string{pkgconfig.EnvDoNotTrack: "1"},
		},
		"disable flag and do not track": {
			disable: pkgconfig.BoolTrue, doNotTrack: "1",
			want: map[string]string{
				pkgconfig.EnvDisableTelemetry: pkgconfig.BoolTrue,
				pkgconfig.EnvDoNotTrack:       "1",
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(pkgconfig.EnvDisableTelemetry, tt.disable)
			t.Setenv(pkgconfig.EnvDoNotTrack, tt.doNotTrack)
			env := map[string]string{}
			addTelemetryEnv(env)
			assert.Equal(t, tt.want, env)
		})
	}
}

func TestAddTelemetryEnvSharesTheIdentityWithoutAnOptOut(t *testing.T) {
	t.Setenv(pkgconfig.EnvDisableTelemetry, "")
	t.Setenv(pkgconfig.EnvDoNotTrack, "0")
	t.Setenv(pkgconfig.EnvTelemetryDistinctID, "distinct-id-for-test")
	env := map[string]string{}
	addTelemetryEnv(env)
	assert.Equal(
		t,
		map[string]string{pkgconfig.EnvTelemetryDistinctID: "distinct-id-for-test"},
		env,
	)
}
