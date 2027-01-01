package probe

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsolatedProbeChecksAClosedSidecarPort(t *testing.T) {
	proxy := netip.MustParseAddrPort("10.0.0.1:3128")
	assert.Equal(t, "10.0.0.1:3127",
		resolveTargets(Config{Proxy: proxy, Isolated: true})[1].String())
	report := Report{V: version}
	for i, name := range checkNames {
		result := Blocked
		if i == 0 {
			result = Reached
		}
		if name == DNSEmbedded {
			name = ProxyClosed
		}
		report.Checks = append(report.Checks, CheckResult{Name: name, Result: result})
	}
	assert.Equal(t, OK, Judge(report, Host{Isolated: true}).Status)
	assert.Equal(t, Failed, Judge(report, Host{}).Status)
	report.Checks[1].Result = Error
	assert.Equal(t, []string{ProxyClosed}, Judge(report, Host{Isolated: true}).FailedChecks)
}
