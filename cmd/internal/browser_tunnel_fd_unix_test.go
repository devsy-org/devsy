//go:build !windows

package cmdinternal

import (
	"errors"
	"net/netip"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBoundEndpointMatchLabel(t *testing.T) {
	v4 := boundEndpoint{ip: netip.MustParseAddr("127.0.0.1"), port: 8080}
	v6 := boundEndpoint{ip: netip.MustParseAddr("::1"), port: 8080}
	wild := boundEndpoint{ip: netip.MustParseAddr("0.0.0.0"), port: 8080}
	v6Only := boundEndpoint{ip: netip.IPv6Unspecified(), port: 8080}
	dual := boundEndpoint{ip: netip.IPv6Unspecified(), port: 8080, dualStack: true}
	public := boundEndpoint{ip: netip.MustParseAddr("192.0.2.7"), port: 8080}
	const (
		mismatch      = "does not match the label"
		notHost       = "not an IP address or localhost"
		badPort       = "label port"
		loopbackLabel = inheritedLoopbackHost + ":8080"
		wildcardLabel = "0.0.0.0:8080"
	)

	tests := []struct {
		name  string
		bound boundEndpoint
		label string
		want  string
	}{
		{"ip literal", v4, "127.0.0.1:8080", ""},
		{"ipv6 literal", v6, "[::1]:8080", ""},
		{"localhost on ipv4 loopback", v4, loopbackLabel, ""},
		{"localhost on ipv6 loopback", v6, loopbackLabel, ""},
		{"localhost any case with dot", v4, "LocalHost.:8080", ""},
		{"wildcard bind named literally", wild, wildcardLabel, ""},
		{"dual stack covers ipv4 wildcard", dual, wildcardLabel, ""},
		{"ipv6 only does not cover ipv4", v6Only, wildcardLabel, mismatch},
		{"v4 does not cover ipv6 wildcard", wild, "[::]:8080", mismatch},
		{"dual stack is not loopback", dual, loopbackLabel, mismatch},
		{"scoped label does not match unscoped listener", v6, "[::1%lo0]:8080", "scoped IPv6"},
		{"port differs", v4, "127.0.0.1:8081", mismatch},
		{"address differs", v4, "127.0.0.2:8080", mismatch},
		{"localhost on a public address", public, loopbackLabel, mismatch},
		{"localhost on a wildcard bind", wild, loopbackLabel, mismatch},
		{"plus sign port", v4, "127.0.0.1:+8080", badPort},
		{"leading zero port", v4, "127.0.0.1:08080", badPort},
		{"empty port", v4, "127.0.0.1:", badPort},
		{"port zero", v4, "127.0.0.1:0", badPort},
		{"port greater than 65535", v4, "127.0.0.1:65536", badPort},
		{"ipv4-mapped label", v4, "[::ffff:127.0.0.1]:8080", ""},
		{"host name", v4, "example.test:8080", notHost},
		{"empty host", v4, ":8080", notHost},
		{"no port", v4, inheritedLoopbackHost, "label is not host:port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			label, err := parseListenerLabel(tt.label)
			if err == nil {
				err = tt.bound.matchLabel(label)
			}
			if tt.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestEndpointOfSockaddr(t *testing.T) {
	got, err := endpointOfSockaddr(&syscall.SockaddrInet4{Port: 80, Addr: [4]byte{127, 0, 0, 1}})
	require.NoError(t, err)
	require.Equal(t, boundEndpoint{ip: netip.MustParseAddr("127.0.0.1"), port: 80}, got)

	mapped := netip.MustParseAddr("::ffff:127.0.0.1").As16()
	got, err = endpointOfSockaddr(&syscall.SockaddrInet6{Port: 81, Addr: mapped})
	require.NoError(t, err)
	require.Equal(t, boundEndpoint{ip: netip.MustParseAddr("127.0.0.1"), port: 81}, got)

	_, err = endpointOfSockaddr(&syscall.SockaddrUnix{Name: "/tmp/x"})
	require.ErrorContains(t, err, "not a TCP/IP socket")

	_, err = endpointOfSockaddr(&syscall.SockaddrInet6{Port: 82, ZoneId: 1})
	require.ErrorContains(t, err, "scoped IPv6 listener")
}

func TestBoundEndpointReadsIPv6Only(t *testing.T) {
	for _, only := range []int{0, 1} {
		t.Run(map[int]string{0: "dual stack", 1: "IPv6 only"}[only], func(t *testing.T) {
			fd, err := syscall.Socket(syscall.AF_INET6, syscall.SOCK_STREAM, syscall.IPPROTO_TCP)
			if errors.Is(err, syscall.EAFNOSUPPORT) {
				t.Skip("IPv6 is unavailable")
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = syscall.Close(fd) })
			require.NoError(
				t,
				syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, only),
			)
			require.NoError(t, syscall.Bind(fd, &syscall.SockaddrInet6{}))

			got, err := boundEndpointOf(fd)
			require.NoError(t, err)
			require.Equal(t, netip.IPv6Unspecified(), got.ip)
			require.Equal(t, only == 0, got.dualStack)
		})
	}
}
