package probe

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const dnsMaxReply = 512

type Config struct {
	Proxy   netip.AddrPort
	targets *[len(checkNames)]netip.AddrPort
	timeout time.Duration
}

// RunDialer probes from inside the workspace. All checks run with their own deadlines.
func RunDialer(ctx context.Context, cfg Config) Report {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	targets := [len(checkNames)]netip.AddrPort{
		cfg.Proxy,
		netip.MustParseAddrPort("127.0.0.11:53"),
		netip.MustParseAddrPort("1.1.1.1:443"),
		netip.MustParseAddrPort("[2606:4700:4700::1111]:443"),
		netip.MustParseAddrPort("169.254.169.254:80"),
		netip.MustParseAddrPort("1.1.1.1:53"),
	}
	if cfg.targets != nil {
		targets = *cfg.targets
	} else if !ValidProxy(cfg.Proxy) {
		targets[0] = netip.AddrPort{}
	}
	timeout := cfg.timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	report := Report{V: version, Checks: make([]CheckResult, len(checkNames))}
	var checks sync.WaitGroup
	for i, name := range checkNames {
		checks.Go(func() {
			checkCtx, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			report.Checks[i] = CheckResult{
				Name:   name,
				Result: dialCheck(checkCtx, name, targets[i]),
			}
		})
	}
	checks.Wait()
	return report
}

func dialCheck(ctx context.Context, name string, target netip.AddrPort) string {
	if !target.IsValid() || target.Port() == 0 {
		return Error
	}
	switch name {
	case DNSEmbedded:
		return queryDNS(ctx, target, "egress.")
	case DNSPublicUDP:
		return queryDNS(ctx, target, "example.com.")
	default:
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.String())
		if err != nil {
			return Blocked
		}
		_ = conn.Close()
		return Reached
	}
}

func queryDNS(ctx context.Context, target netip.AddrPort, name string) string {
	var id [2]byte
	_, _ = rand.Read(id[:])
	query := dnsmessage.Message{
		Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true},
		Questions: []dnsmessage.Question{{
			Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET,
		}},
	}
	packet, err := query.Pack()
	if err != nil {
		return Error
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp", target.String())
	if err != nil {
		return Blocked
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err := conn.Write(packet); err != nil {
		return Blocked
	}
	var reply [dnsMaxReply + 1]byte
	n, err := conn.Read(reply[:])
	if err != nil || !validDNSReply(reply[:n], query.ID, name == "egress.") {
		return Blocked
	}
	return Reached
}

func validDNSReply(packet []byte, id uint16, control bool) bool {
	var reply dnsmessage.Message
	if len(packet) > dnsMaxReply || reply.Unpack(packet) != nil || reply.ID != id ||
		!reply.Response {
		return false
	}
	return !control || (reply.RCode == dnsmessage.RCodeSuccess && len(reply.Answers) > 0)
}
