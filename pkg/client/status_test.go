package client_test

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/stretchr/testify/require"
)

func TestParseStatusNormalizesProviderOutput(t *testing.T) {
	tests := []struct {
		input string
		want  client.Status
	}{
		{input: "  running\r\n", want: client.StatusRunning},
		{input: "BUSY", want: client.StatusBusy},
		{input: "\tStOpPeD ", want: client.StatusStopped},
		{input: "notfound", want: client.StatusNotFound},
		{input: " provisioning\n", want: client.StatusProvisioning},
		{input: "Failed", want: client.StatusFailed},
	}

	for _, test := range tests {
		t.Run(string(test.want), func(t *testing.T) {
			got, err := client.ParseStatus(test.input)
			require.NoError(t, err)
			require.Equal(t, test.want, got)
		})
	}
}

func TestParseStatusRejectsUnknownOrMissingOutput(t *testing.T) {
	for _, input := range []string{"starting", "not found", " \r\n"} {
		t.Run(input, func(t *testing.T) {
			got, err := client.ParseStatus(input)
			require.ErrorContains(t, err, "unrecognized status")
			require.Equal(t, client.Status(client.StatusNotFound), got)
		})
	}
}
