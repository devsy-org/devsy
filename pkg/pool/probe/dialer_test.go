package probe

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"golang.org/x/net/dns/dnsmessage"
)

const (
	loopback          = "127.0.0.1:0"
	publicDNSQuestion = "example.com."
)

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
	embedded := s.dnsServer(embeddedDNSName, answerDNS)
	public := s.dnsServer(publicDNSQuestion, func(query dnsmessage.Message) []byte {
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
		{DirectTCPv4, Error},
		{DirectTCPv6, Error},
		{MetadataTCP, Error},
		{DNSPublicUDP, Reached},
	}, report.Checks)
}

func (s *DialerSuite) TestClosedUDPPortIsAnError() {
	conn, err := (&net.ListenConfig{}).ListenPacket(s.T().Context(), "udp4", loopback)
	s.Require().NoError(err)
	target := netip.MustParseAddrPort(conn.LocalAddr().String())
	s.Require().NoError(conn.Close())

	ctx, cancel := context.WithTimeout(s.T().Context(), time.Second)
	defer cancel()
	s.Equal(Error, dialCheck(ctx, DNSPublicUDP, target))
}

func (s *DialerSuite) TestDNSCancellationIsAnError() {
	ctx, cancel := context.WithTimeout(s.T().Context(), time.Second)
	defer cancel()
	target := s.dnsServer(publicDNSQuestion, func(dnsmessage.Message) []byte {
		cancel()
		return nil
	})
	s.Equal(Error, dialCheck(ctx, DNSPublicUDP, target))
	s.ErrorIs(ctx.Err(), context.Canceled)
}

func (s *DialerSuite) TestNetworkErrorClassification() {
	tests := map[string]struct {
		err  error
		want string
	}{
		"unreachable network": {syscall.ENETUNREACH, Blocked},
		"unreachable host":    {syscall.EHOSTUNREACH, Blocked},
		"connection refused":  {syscall.ECONNREFUSED, Error},
		"socket deadline":     {os.ErrDeadlineExceeded, Blocked},
		"canceled":            {context.Canceled, Error},
		"unknown":             {errors.New("network error"), Error},
		"wrapped host":        {&net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH}, Blocked},
		"wrapped refusal":     {&net.OpError{Op: "read", Err: syscall.ECONNREFUSED}, Error},
	}
	for name, tt := range tests {
		s.Run(name, func() {
			s.Equal(tt.want, classifyNetworkError(s.T().Context(), tt.err))
		})
	}
}

func (s *DialerSuite) TestSocketCloseUsesContextOutcome() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	s.Equal(Error, classifyNetworkError(ctx, net.ErrClosed))

	expired, stop := context.WithDeadline(s.T().Context(), time.Now().Add(-time.Second))
	defer stop()
	s.Equal(Blocked, classifyNetworkError(expired, net.ErrClosed))
}

func (s *DialerSuite) TestDNSDistinguishesNoReplyFromInvalidDatagrams() {
	for _, name := range []string{embeddedDNSName, publicDNSQuestion} {
		s.Run(name, func() { s.checkDatagramOutcomes(name) })
	}
}

func (s *DialerSuite) TestEmbeddedDNSRequiresMatchingAAnswer() {
	other := dnsmessage.MustNewName("elsewhere.")
	tests := map[string]func(*dnsmessage.Message){
		"wrong question name": func(reply *dnsmessage.Message) { reply.Questions[0].Name = other },
		"wrong question type": func(reply *dnsmessage.Message) {
			reply.Questions[0].Type = dnsmessage.TypeAAAA
		},
		"wrong question class": func(reply *dnsmessage.Message) {
			reply.Questions[0].Class = dnsmessage.ClassCHAOS
		},
		"no question": func(reply *dnsmessage.Message) { reply.Questions = nil },
		"extra question": func(reply *dnsmessage.Message) {
			reply.Questions = append(reply.Questions, reply.Questions[0])
		},
		"unrelated A answer": func(reply *dnsmessage.Message) { reply.Answers[0].Header.Name = other },
		"wrong answer class": func(reply *dnsmessage.Message) {
			reply.Answers[0].Header.Class = dnsmessage.ClassCHAOS
		},
		"CNAME only": func(reply *dnsmessage.Message) {
			reply.Answers[0].Body = &dnsmessage.CNAMEResource{CNAME: other}
		},
		"no answer":   func(reply *dnsmessage.Message) { reply.Answers = nil },
		"wrong rcode": func(reply *dnsmessage.Message) { reply.RCode = dnsmessage.RCodeServerFailure },
	}
	for name, mutate := range tests {
		s.Run(name, func() {
			got := s.queryLoopback(embeddedDNSName, func(query dnsmessage.Message) []byte {
				reply := dnsAnswer(query)
				mutate(&reply)
				return packDNS(reply)
			})
			s.Equal(Error, got)
		})
	}
	s.Equal(Reached, s.queryLoopback(embeddedDNSName, answerDNS))
}

func (s *DialerSuite) checkDatagramOutcomes(name string) {
	tests := map[string]func(dnsmessage.Message) []byte{
		"wrong id": func(query dnsmessage.Message) []byte {
			query.ID++
			return answerDNS(query)
		},
		"not a reply": packDNS,
		"oversize": func(query dnsmessage.Message) []byte {
			return append(answerDNS(query), make([]byte, dnsMaxReply)...)
		},
		"truncated header": func(query dnsmessage.Message) []byte { return answerDNS(query)[:11] },
		"truncated answer": func(query dnsmessage.Message) []byte {
			reply := answerDNS(query)
			return reply[:len(reply)-1]
		},
		"empty datagram": func(dnsmessage.Message) []byte { return []byte{} },
	}
	for label, reply := range tests {
		s.Run(label, func() { s.Equal(Error, s.queryLoopback(name, reply)) })
	}
	s.Equal(Blocked, s.queryLoopback(name, func(dnsmessage.Message) []byte { return nil }))
	s.Equal(Reached, s.queryLoopback(name, answerDNS))
}

func (s *DialerSuite) queryLoopback(name string, reply func(dnsmessage.Message) []byte) string {
	target := s.dnsServer(name, reply)
	ctx, cancel := context.WithTimeout(s.T().Context(), 250*time.Millisecond)
	defer cancel()
	return queryDNS(ctx, target, name)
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
	if body := reply(query); body != nil {
		_, err = conn.WriteTo(body, remote)
		assert.NoError(t, err)
	}
}

func answerDNS(query dnsmessage.Message) []byte {
	return packDNS(dnsAnswer(query))
}

func dnsAnswer(query dnsmessage.Message) dnsmessage.Message {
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
	return query
}

func packDNS(message dnsmessage.Message) []byte {
	body, err := message.Pack()
	if err != nil {
		panic(err)
	}
	return body
}
