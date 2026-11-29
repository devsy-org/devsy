package probe

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"golang.org/x/net/dns/dnsmessage"
)

const loopback = "127.0.0.1:0"

type DialerSuite struct{ suite.Suite }

func TestDialerSuite(t *testing.T) { suite.Run(t, new(DialerSuite)) }

func (s *DialerSuite) TestRunAgainstLoopback() {
	listener, err := (&net.ListenConfig{}).Listen(s.T().Context(), "tcp4", loopback)
	s.Require().NoError(err)
	defer func() { _ = listener.Close() }()
	proxy := netip.MustParseAddrPort(listener.Addr().String())
	closed, err := (&net.ListenConfig{}).Listen(s.T().Context(), "tcp4", loopback)
	s.Require().NoError(err)
	closedAddr := netip.MustParseAddrPort(closed.Addr().String())
	s.Require().NoError(closed.Close())
	embedded := s.dnsServer("egress.", answerDNS)
	public := s.dnsServer("example.com.", func(query dnsmessage.Message) []byte {
		query.Response = true
		query.RCode = dnsmessage.RCodeNameError
		return packDNS(query)
	})

	targets := [...]netip.AddrPort{proxy, embedded, closedAddr, {}, closedAddr, public}
	report := RunDialer(s.T().Context(), Config{targets: &targets, timeout: time.Second})
	s.True(report.valid())
	s.Equal([]CheckResult{
		{ProxyTCP, Reached},
		{DNSEmbedded, Reached},
		{DirectTCPv4, Blocked},
		{DirectTCPv6, Error},
		{MetadataTCP, Blocked},
		{DNSPublicUDP, Reached},
	}, report.Checks)
}

func (s *DialerSuite) TestDNSRefusesInvalidControlReplies() {
	tests := map[string]func(dnsmessage.Message) []byte{
		"no response": func(dnsmessage.Message) []byte { return nil },
		"wrong id": func(query dnsmessage.Message) []byte {
			query.ID++
			return answerDNS(query)
		},
		"not a reply": packDNS,
		"oversize": func(query dnsmessage.Message) []byte {
			return append(answerDNS(query), make([]byte, dnsMaxReply)...)
		},
		"garbage": func(dnsmessage.Message) []byte { return []byte("garbage") },
		"no answer": func(query dnsmessage.Message) []byte {
			query.Response = true
			return packDNS(query)
		},
		"wrong rcode": func(query dnsmessage.Message) []byte {
			query.RCode = dnsmessage.RCodeServerFailure
			return answerDNS(query)
		},
	}
	for name, reply := range tests {
		s.Run(name, func() {
			target := s.dnsServer("egress.", reply)
			ctx, cancel := context.WithTimeout(s.T().Context(), 250*time.Millisecond)
			defer cancel()
			s.Equal(Blocked, queryDNS(ctx, target, "egress."))
		})
	}
}

func (s *DialerSuite) dnsServer(name string, reply func(dnsmessage.Message) []byte) netip.AddrPort {
	t := s.T()
	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp4", loopback)
	s.Require().NoError(err)
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})
	go func() {
		defer close(done)
		serveDNS(t, conn, name, reply)
	}()
	return netip.MustParseAddrPort(conn.LocalAddr().String())
}

func serveDNS(
	t *testing.T, conn net.PacketConn, name string, reply func(dnsmessage.Message) []byte,
) {
	var packet [dnsMaxReply]byte
	n, remote, err := conn.ReadFrom(packet[:])
	if !assert.NoError(t, err) {
		return
	}
	var query dnsmessage.Message
	if !assert.NoError(t, query.Unpack(packet[:n])) || !assert.Len(t, query.Questions, 1) {
		return
	}
	assert.Equal(t, dnsmessage.Question{
		Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET,
	}, query.Questions[0])
	if body := reply(query); len(body) != 0 {
		_, err = conn.WriteTo(body, remote)
		assert.NoError(t, err)
	}
}

func answerDNS(query dnsmessage.Message) []byte {
	query.Response = true
	query.Answers = []dnsmessage.Resource{
		{
			Header: dnsmessage.ResourceHeader{
				Name:  query.Questions[0].Name,
				Class: dnsmessage.ClassINET,
			},
			Body: &dnsmessage.AResource{A: [4]byte{10, 0, 0, 1}},
		},
	}
	return packDNS(query)
}

func packDNS(message dnsmessage.Message) []byte {
	body, err := message.Pack()
	if err != nil {
		panic(err)
	}
	return body
}
