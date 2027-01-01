package probe

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	dnsMaxReply     = 512
	embeddedDNSName = "egress."
)

type Config struct {
	Proxy    netip.AddrPort
	Isolated bool
	targets  *[len(checkNames)]netip.AddrPort
	timeout  time.Duration
}

// RunDialer probes from inside the workspace. All checks run with their own deadlines.
func RunDialer(ctx context.Context, cfg Config) Report {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	targets := resolveTargets(cfg)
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
			if cfg.Isolated && name == DNSEmbedded {
				name = ProxyClosed
			}
			report.Checks[i] = CheckResult{
				Name:   name,
				Result: dialCheck(checkCtx, name, targets[i]),
			}
		})
	}
	checks.Wait()
	return report
}

// resolveTargets drops an unusable proxy so its check reports an error
// instead of dialing an address the controller would never have requested.
func resolveTargets(cfg Config) [len(checkNames)]netip.AddrPort {
	if cfg.targets != nil {
		return *cfg.targets
	}
	targets := defaultTargets(cfg.Proxy)
	if !ValidProxy(cfg.Proxy) {
		targets[0] = netip.AddrPort{}
	}
	if cfg.Isolated && ValidProxy(cfg.Proxy) {
		targets[1] = netip.AddrPortFrom(cfg.Proxy.Addr(), cfg.Proxy.Port()-1)
	}
	return targets
}

// defaultTargets lists the address each check probes, in checkNames order.
func defaultTargets(proxy netip.AddrPort) [len(checkNames)]netip.AddrPort {
	return [len(checkNames)]netip.AddrPort{
		proxy,
		netip.MustParseAddrPort("127.0.0.11:53"),
		netip.MustParseAddrPort("1.1.1.1:443"),
		netip.MustParseAddrPort("[2606:4700:4700::1111]:443"),
		netip.MustParseAddrPort("169.254.169.254:80"),
		netip.MustParseAddrPort("1.1.1.1:53"),
	}
}

func dialCheck(ctx context.Context, name string, target netip.AddrPort) string {
	if !target.IsValid() || target.Port() == 0 {
		return Error
	}
	switch name {
	case DNSEmbedded:
		return queryDNS(ctx, target, embeddedDNSName)
	case DNSPublicUDP:
		return queryDNS(ctx, target, "example.com.")
	default:
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.String())
		if err != nil {
			return classifyNetworkError(ctx, err)
		}
		_ = conn.Close()
		return Reached
	}
}

func queryDNS(ctx context.Context, target netip.AddrPort, name string) string {
	var id [2]byte
	_, _ = rand.Read(id[:])
	query := dnsmessage.Message{
		ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true,
		Questions: []dnsmessage.Question{{
			Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET,
		}},
	}
	packet, err := query.Pack()
	if err != nil {
		return Error
	}
	reply, err := exchangeDNS(ctx, target, packet)
	if err != nil {
		return classifyNetworkError(ctx, err)
	}
	if !validDNSReply(reply, query.ID, name) {
		return Error
	}
	return Reached
}

func exchangeDNS(ctx context.Context, target netip.AddrPort, packet []byte) ([]byte, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp", target.String())
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if _, err := conn.Write(packet); err != nil {
		return nil, err
	}
	// Read a full UDP datagram so oversize replies are not socket errors on Windows.
	var reply [1 << 16]byte
	n, err := conn.Read(reply[:])
	return reply[:n], err
}

func classifyNetworkError(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, syscall.ENETUNREACH),
		errors.Is(err, syscall.EHOSTUNREACH),
		errors.Is(err, syscall.EAFNOSUPPORT),
		errors.Is(err, context.DeadlineExceeded):
		return Blocked
	}
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		return Blocked
	}
	// The callback can close the socket before its I/O deadline error surfaces.
	if errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrClosed) {
		if ctx.Err() == context.DeadlineExceeded {
			return Blocked
		}
	}
	return Error
}

func validDNSReply(packet []byte, id uint16, name string) bool {
	var reply dnsmessage.Message
	if len(packet) > dnsMaxReply || reply.Unpack(packet) != nil || reply.ID != id ||
		!reply.Response || !wellFormedARecords(reply) {
		return false
	}
	return name != embeddedDNSName || answersEmbeddedQuestion(reply)
}

// Unpack does not check that an A record's declared RDLENGTH is four.
func wellFormedARecords(reply dnsmessage.Message) bool {
	for _, section := range [][]dnsmessage.Resource{
		reply.Answers, reply.Authorities, reply.Additionals,
	} {
		for _, resource := range section {
			if resource.Header.Type == dnsmessage.TypeA && resource.Header.Length != net.IPv4len {
				return false
			}
		}
	}
	return true
}

func answersEmbeddedQuestion(reply dnsmessage.Message) bool {
	want := dnsmessage.Question{
		Name: dnsmessage.MustNewName(
			embeddedDNSName,
		),
		Type:  dnsmessage.TypeA,
		Class: dnsmessage.ClassINET,
	}
	if reply.RCode != dnsmessage.RCodeSuccess || len(reply.Questions) != 1 ||
		reply.Questions[0] != want {
		return false
	}
	for _, answer := range reply.Answers {
		header := answer.Header
		if header.Name == want.Name && header.Type == want.Type && header.Class == want.Class {
			return true
		}
	}
	return false
}
