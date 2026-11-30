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
		"do not track upper":       {doNotTrack: "TRUE", want: true},
		"do not track title":       {doNotTrack: "True", want: true},
		"do not track padded":      {doNotTrack: " 1", want: false},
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
		})
	}
}

func TestDoNotTrackAcceptsOneAndTrueInAnyCase(t *testing.T) {
	for value, want := range map[string]bool{
		"1": true, "true": true, "TRUE": true, "True": true, "tRuE": true,
		"": false, "0": false, BoolFalse: false, "yes": false, "11": false,
		" 1": false, "true ": false,
	} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(EnvDoNotTrack, value)
			assert.Equal(t, want, DoNotTrack())
		})
	}
}
