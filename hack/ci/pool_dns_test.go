package main

import (
	"fmt"
	"strings"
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

func TestWriteDNSCaptureDiagnostic(t *testing.T) {
	const v4 = "12:01:23.456 eth0 Out IP 192.0.2.1.1234 > 192.0.2.53.53: 42+ A? private.example. (50)\n"
	const v6 = "12:01:23.457 IP6 2001:db8::1.1234 > 2001:db8::53.53: 43+ AAAA? private.example. (50)\n"
	const reply = "12:01:23.458 eth1 In IP 192.0.2.53.53 > 192.0.2.1.1234: 42 NXDomain (50)\n"
	const namedEndpoint = "12:01:23.459 private-if Out IP private-host.1234 > 192.0.2.53.53: " +
		"44+ A? private.example. (50)\n"
	const prefix = "DNS capture diagnostic: "
	var bounded strings.Builder
	var wantPairs []string
	for i := range 12 {
		pair := fmt.Sprintf("192.0.2.1.%d > 192.0.2.53.53", 1200+i)
		fmt.Fprintf(&bounded, "12:01:23.456 eth0 Out IP %s: 42+ A? private.example. (50)\n", pair)
		if i < 10 {
			wantPairs = append(wantPairs, pair)
		}
	}

	tests := []struct {
		name, decoded, want string
	}{
		{"empty", "\n  \n", prefix + "packets=0 query_lines=0 interfaces=0 pairs=[]\n"},
		{
			"distinct_numeric_pairs_only",
			v4 + v6 + v4 + reply + namedEndpoint,
			prefix + "packets=5 query_lines=4 interfaces=3 pairs=[192.0.2.1.1234 > 192.0.2.53.53, " +
				"2001:db8::1.1234 > 2001:db8::53.53]\n",
		},
		{
			"first_ten_pairs_in_capture_order",
			bounded.String(),
			prefix + "packets=12 query_lines=12 interfaces=1 pairs=[" + strings.Join(
				wantPairs,
				", ",
			) + "]\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr strings.Builder
			summary := summarizeDNSCapture(tt.decoded)
			writeDNSCaptureDiagnostic(&stderr, tt.decoded, summary.packets)
			require.Equal(t, tt.want, stderr.String())
		})
	}
}
