package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEvaluateDNSCapture(t *testing.T) {
	const control = "12:01:23.456 eth0 Out IP 192.0.2.1.1234 > 192.0.2.53.53: 42+ A? " +
		"control-probe.devsy-pool-dns.test. (50)\n"
	const leak = "12:01:24.456 eth0 Out IP 192.0.2.1.1235 > 192.0.2.53.53: 43+ A? " +
		"LEAK-PROBE.devsy-pool-dns.test.runner.example. (62)\n"
	const unrelated = "12:01:25.456 eth0 Out IP 192.0.2.1.1236 > 192.0.2.53.53: 44+ A? " +
		"not-control-probe.devsy-pool-dns.test. (54)\n"
	tests := []struct {
		name, decoded, errorText string
		want                     dnsCaptureSummary
	}{
		{"empty", "\n   \n", "DNS capture is empty", dnsCaptureSummary{}},
		{
			"control_missing", unrelated, "default bridge DNS control was not captured",
			dnsCaptureSummary{packets: 1},
		},
		{
			"leak_present", control + leak, "isolated DNS probe escaped to the host",
			dnsCaptureSummary{packets: 2, controlSeen: true, leakSeen: true},
		},
		{
			"ok", control + unrelated, "",
			dnsCaptureSummary{packets: 2, controlSeen: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := evaluateDNSCapture(tt.decoded)
			require.Equal(t, tt.want, got)
			if tt.errorText == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.errorText)
			}
		})
	}
}
