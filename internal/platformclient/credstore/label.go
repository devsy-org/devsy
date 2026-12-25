package credstore

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/platformclient"
)

// GatewayLabelFallback stands for a stored gateway URL that cannot be shown.
// A valid but unusual host (an IDN, an underscore, a trailing dot) gets it
// too, so it does not mean the gateway was not contacted.
const GatewayLabelFallback = "stored login (gateway address not shown)"

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// GatewayLabel names the gateway of a stored login for output. It shows a
// scheme, a host and a port only after each has been checked, so nothing else a
// stored URL can carry (credentials, query values, text after the host) reaches
// the terminal. A user name and password in the stored URL are dropped before
// the check and never shown. Anything that does not check out gets
// GatewayLabelFallback.
func GatewayLabel(stored string) string {
	base, err := platformclient.NormalizeURL(dropUserinfo(stored))
	if err != nil {
		return GatewayLabelFallback
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return GatewayLabelFallback
	}
	host, ok := labelHost(parsed.Hostname())
	if !ok || !validPort(parsed.Port()) {
		return GatewayLabelFallback
	}
	if parsed.Port() != "" {
		host = net.JoinHostPort(strings.Trim(host, "[]"), parsed.Port())
	}
	return parsed.Scheme + "://" + host
}

// labelHost returns a host name or IP literal that is safe to print, with an
// IPv6 literal in brackets.
func labelHost(host string) (string, bool) {
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", false
		}
		if addr.Is6() {
			return "[" + addr.String() + "]", true
		}
		return addr.String(), true
	}
	return host, hostnamePattern.MatchString(host)
}

func validPort(port string) bool {
	if port == "" {
		return true
	}
	if len(port) > 5 || strings.Trim(port, "0123456789") != "" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

func dropUserinfo(stored string) string {
	parsed, err := url.Parse(strings.TrimSpace(stored))
	if err != nil || parsed.User == nil {
		return stored
	}
	parsed.User = nil
	return parsed.String()
}
