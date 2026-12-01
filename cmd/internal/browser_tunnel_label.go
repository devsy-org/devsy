package cmdinternal

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

const inheritedLoopbackHost = "localhost"

type listenerLabel struct {
	addr string
	ip   netip.Addr // Invalid for localhost, which can match either IP family.
	port int
}

func parseListenerLabel(addr string) (listenerLabel, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return listenerLabel{}, fmt.Errorf("label is not host:port: %w", err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 || strconv.FormatUint(port, 10) != portText {
		return listenerLabel{}, errors.New(
			"label port must be canonical decimal in the range 1 to 65535",
		)
	}
	label := listenerLabel{addr: addr, port: int(port)}
	if strings.EqualFold(strings.TrimSuffix(host, "."), inheritedLoopbackHost) {
		return label, nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return listenerLabel{}, fmt.Errorf("label host %q is not an IP address or localhost", host)
	}
	if ip.Zone() != "" {
		return listenerLabel{}, errors.New("scoped IPv6 listener label is not supported")
	}
	label.ip = ip.Unmap()
	return label, nil
}
