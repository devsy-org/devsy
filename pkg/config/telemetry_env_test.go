package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTelemetryDisabledByEnv(t *testing.T) {
	tests := map[string]struct {
		disable, doNotTrack string
		want                bool
	}{
		"nothing set":              {want: false},
		"disable true":             {disable: BoolTrue, want: true},
		"disable false":            {disable: BoolFalse, want: false},
		"do not track one":         {doNotTrack: "1", want: true},
		"do not track true":        {doNotTrack: BoolTrue, want: true},
		"do not track zero":        {doNotTrack: "0", want: false},
		"do not track empty":       {doNotTrack: "", want: false},
		"do not track other":       {doNotTrack: "yes", want: false},
		"disable false, track one": {disable: BoolFalse, doNotTrack: "1", want: true},
		"disable true, track zero": {disable: BoolTrue, doNotTrack: "0", want: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(EnvDisableTelemetry, tt.disable)
			t.Setenv(EnvDoNotTrack, tt.doNotTrack)
			assert.Equal(t, tt.want, TelemetryDisabledByEnv())
			assert.Equal(t, tt.doNotTrack == "1" || tt.doNotTrack == BoolTrue, DoNotTrack())
		})
	}
}
