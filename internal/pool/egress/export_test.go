//go:build !windows

package egress

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

const TestTunnelHost = tunnelHost

var TestClientHello = realHello

func NewTestLocalDialer(tb testing.TB, dial func(context.Context) (net.Conn, error)) *Dialer {
	tb.Helper()
	return &Dialer{
		policy:   newPolicy(tb, []poolconfig.AllowRule{host(tunnelHost)}),
		resolver: &fakeResolver{answers: addrs(publicAddr)},
		budget:   dialBudget,
		connect: func(ctx context.Context, target netip.AddrPort, verify func(string) error) (net.Conn, error) {
			if err := verify(target.String()); err != nil {
				return nil, err
			}
			return dial(ctx)
		},
	}
}
