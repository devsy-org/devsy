package channel

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/stretchr/testify/suite"
)

const (
	hostA          = "a.example.com"
	peerV4         = "172.17.0.9"
	peerV6         = "2001:db8::1"
	okHost         = `"host":"a.example.com"`
	denyHdr        = `{"t":"deny",` + okHost + `,"port":443,"reason":"not_allowed"`
	readyV1        = `{"t":"ready","proto":1}`
	readyV2        = `{"t":"ready","proto":2,"healthy":true}`
	readyUnhealthy = `{"t":"ready","proto":2,"healthy":false}`

	readyWithoutVersion = `{"t":"ready"}`
	readyWrongVersion   = `{"t":"ready","proto":3,"healthy":true}`
	readySpacedVersion  = `{"t": "ready","proto":1}`
	readyDuplicateProto = `{"t":"ready","proto":1,"proto":1}`
)

type ProtocolSuite struct {
	suite.Suite
}

func TestProtocolSuite(t *testing.T) {
	suite.Run(t, new(ProtocolSuite))
}

func (s *ProtocolSuite) TestGoldenLines() {
	deny, err := EncodeDenial(egress.Denial{
		Target: egress.Target{Host: hostA, Port: 443},
		Reason: egress.PoolNetwork,
		Peer:   netip.MustParseAddr(peerV4),
	})
	s.Require().NoError(err)
	s.Equal(
		`{"t":"deny","host":"a.example.com","port":443,"reason":"pool_network","peer":"172.17.0.9"}`+"\n",
		string(deny),
	)

	redacted, err := EncodeDenial(egress.Denial{
		Target: egress.Target{Port: 443, AddressRedacted: true},
		Reason: egress.BadRequest,
	})
	s.Require().NoError(err)
	s.Equal(`{"t":"deny","redacted":true,"port":443,"reason":"bad_request"}`+"\n", string(redacted))

	allow, err := EncodeAllow(egress.Allow{
		Target: egress.Target{Host: hostA, Port: 443},
		Rule:   egress.RuleAt(2),
	}, 1)
	s.Require().NoError(err)
	s.Equal(`{"t":"allow","host":"a.example.com","port":443,"rule":2,"seq":1}`+"\n", string(allow))

	s.Equal(readyV2+"\n", string(encodeReady(true)))
	s.Equal(readyUnhealthy+"\n", string(encodeReady(false)))
}

func (s *ProtocolSuite) TestEveryLineRoundTrips() {
	for _, d := range []egress.Denial{
		{Target: egress.Target{Host: hostA, Port: 443}, Reason: egress.NotAllowed},
		{Target: egress.Target{Host: "203.0.113.7", Port: 8443}, Reason: egress.IPLiteral},
		{Target: egress.Target{Host: "::ffff:10.0.0.1", Port: 443}, Reason: egress.IPLiteral},
		{Target: egress.Target{Host: peerV6, Port: 1}, Reason: egress.IPLiteral},
		{Target: egress.Target{Port: 0, AddressRedacted: true}, Reason: egress.BadRequest},
		{
			Target: egress.Target{Host: hostA, Port: 443}, Reason: egress.PoolNetwork,
			Peer: netip.MustParseAddr(peerV6),
		},
	} {
		raw, err := EncodeDenial(d)
		s.Require().NoError(err)
		ev, err := Decode(raw)
		s.Require().NoError(err, string(raw))
		s.Equal(KindDeny, ev.Kind)
		s.Equal(d, ev.Denial, string(raw))
	}
	for _, a := range []egress.Allow{
		{Target: egress.Target{Host: hostA, Port: 443}},
		{Target: egress.Target{Host: hostA, Port: 65535}, Rule: egress.RuleAt(0)},
		{Target: egress.Target{Port: 443, AddressRedacted: true}, Rule: egress.RuleAt(MaxRule)},
	} {
		raw, err := EncodeAllow(a, 1)
		s.Require().NoError(err)
		ev, err := Decode(raw)
		s.Require().NoError(err, string(raw))
		s.Equal(KindAllow, ev.Kind)
		s.Equal(a, ev.Allow, string(raw))
	}
	ev, err := Decode(encodeReady(true))
	s.Require().NoError(err)
	s.Equal(KindReady, ev.Kind)
}

func (s *ProtocolSuite) TestDecodeAcceptsALineWithoutItsNewline() {
	_, err := Decode([]byte(readyV2))
	s.NoError(err)
}

func (s *ProtocolSuite) TestDecodeRejectsExtraWhitespace() {
	for _, raw := range []string{readyV2 + "\n\n", readyV2 + "\r\n", readyV2 + " ", " " + readyV2} {
		ev, err := Decode([]byte(raw))
		s.Equal(Event{}, ev, raw)
		s.Same(errInvalid, err, raw)
	}
}

func (s *ProtocolSuite) TestDecodeRejectsMaxLengthPaddedJSON() {
	raw := readyV2 + strings.Repeat(" ", MaxLine-len(readyV2))
	s.Len(raw, MaxLine)
	ev, err := Decode([]byte(raw))
	s.Equal(Event{}, ev)
	s.Same(errInvalid, err)
}

func (s *ProtocolSuite) TestDecodeRefusalsReturnZeroAndFixedError() {
	for name, raw := range map[string]string{
		"empty":                "",
		"only a newline":       "\n",
		"over max length":      `{"t":"deny","host":"` + strings.Repeat("a", MaxLine) + `"}`,
		"decode failure":       `{"t":`,
		"trailing value":       readyV2 + ` {}`,
		"unknown kind":         `{"t":"nope"}`,
		"bad deny":             `{"t":"deny",` + okHost + `,"port":443,"reason":"invalid"}`,
		"allow reordered":      `{"t":"allow","port":443,` + okHost + `,"seq":1}`,
		"allow escaped host":   `{"t":"allow","host":"a\u002eexample.com","port":443,"seq":1}`,
		"deny spaced":          `{"t": "deny",` + okHost + `,"port":443,"reason":"not_allowed"}`,
		"deny cased key":       `{"t":"deny","HOST":"a.example.com","port":443,"reason":"not_allowed"}`,
		"ack duplicate key":    `{"t":"ack","seq":1,"seq":1,"verdict":"accept"}`,
		"ack reordered":        `{"t":"ack","verdict":"accept","seq":1}`,
		"ready trailing space": readyV2 + " ",
		"decimal seq":          `{"t":"ack","seq":1.0,"verdict":"accept"}`,
		"exponent seq":         `{"t":"ack","seq":1e0,"verdict":"accept"}`,
		"leading zero seq":     `{"t":"ack","seq":01,"verdict":"accept"}`,
		"decimal port":         `{"t":"allow",` + okHost + `,"port":443.0,"seq":1}`,
	} {
		ev, err := Decode([]byte(raw))
		s.Equal(Event{}, ev, name)
		s.Require().Same(errInvalid, err, name)
		s.Equal("invalid egress event", err.Error(), name)
	}
}

func (s *ProtocolSuite) TestDecodeRefusesAnythingElse() {
	long := strings.Repeat("a", MaxLine)
	for name, raw := range map[string]string{
		"empty":                "",
		"only a newline":       "\n",
		"empty object":         `{}`,
		"unknown kind":         `{"t":"nope"}`,
		"unknown field":        `{"t":"ready","proto":1,"extra":1}`,
		"session field":        `{"t":"allow",` + okHost + `,"port":443,"session":"p-other-aaaaaaaaaa","seq":1}`,
		"not json":             `deny a.example.com`,
		"array":                `[]`,
		"null":                 `null`,
		"string port":          `{"t":"allow",` + okHost + `,"port":"443","seq":1}`,
		"trailing object":      readyV2 + readyV2,
		"duplicate key":        `{"t":"ready","t":"ready","proto":1}`,
		"duplicate host":       `{"t":"allow","host":"a.example.com","host":"b.example.com","port":443,"seq":1}`,
		"cased key":            `{"T":"ready","proto":1}`,
		"cased field":          `{"t":"allow","HOST":"a.example.com","port":443,"seq":1}`,
		"reordered fields":     `{"t":"allow","port":443,"host":"a.example.com","seq":1}`,
		"spaced":               readySpacedVersion,
		"escaped letter":       `{"t":"rea\u0064y","proto":1}`,
		"explicit zero rule":   `{"t":"allow","host":"a.example.com","port":443,"rule":null,"seq":1}`,
		"false flag":           `{"t":"allow","host":"a.example.com","port":443,"redacted":false,"seq":1}`,
		"trailing text":        readyV2 + " x",
		"two lines":            readyV2 + "\n" + readyV2,
		"ready with port":      `{"t":"ready","port":443,"proto":1}`,
		"unknown reason":       `{"t":"deny",` + okHost + `,"port":443,"reason":"made_up"}`,
		"no reason":            `{"t":"deny",` + okHost + `,"port":443}`,
		"upper case host":      `{"t":"allow","host":"A.example.com","port":443,"seq":1}`,
		"trailing dot":         `{"t":"allow","host":"a.example.com.","port":443,"seq":1}`,
		"space in host":        `{"t":"allow","host":"a b.com","port":443,"seq":1}`,
		"underscore host":      `{"t":"allow","host":"a_b.example.com","port":443,"seq":1}`,
		"internal host":        `{"t":"allow","host":"db.internal","port":443,"seq":1}`,
		"no dot host":          `{"t":"allow","host":"localhost","port":443,"seq":1}`,
		"unicode host":         `{"t":"allow","host":"a.exämple.com","port":443,"seq":1}`,
		"zoned literal":        `{"t":"allow","host":"fe80::1%eth0","port":443,"seq":1}`,
		"upper case literal":   `{"t":"allow","host":"2001:DB8::1","port":443,"seq":1}`,
		"padded literal":       `{"t":"allow","host":"2001:0db8::1","port":443,"seq":1}`,
		"redacted and host":    `{"t":"allow","redacted":true,` + okHost + `,"port":443,"seq":1}`,
		"no host":              `{"t":"allow","port":443,"seq":1}`,
		"port too big":         `{"t":"allow",` + okHost + `,"port":65536,"seq":1}`,
		"negative port":        `{"t":"deny",` + okHost + `,"port":-1,"reason":"not_allowed"}`,
		"allow port zero":      `{"t":"allow",` + okHost + `,"seq":1}`,
		"allow with reason":    `{"t":"allow",` + okHost + `,"port":443,"reason":"not_allowed","seq":1}`,
		"allow with peer":      `{"t":"allow",` + okHost + `,"port":443,"peer":"` + peerV4 + `","seq":1}`,
		"deny with rule":       denyHdr + `,"rule":1}`,
		"negative rule":        `{"t":"allow",` + okHost + `,"port":443,"rule":-1,"seq":1}`,
		"rule too big":         `{"t":"allow",` + okHost + `,"port":443,"rule":65536,"seq":1}`,
		"zoned peer":           denyHdr + `,"peer":"fe80::1%eth0"}`,
		"mapped peer":          denyHdr + `,"peer":"::ffff:1.2.3.4"}`,
		"upper case peer":      denyHdr + `,"peer":"2001:DB8::1"}`,
		"peer not an address":  denyHdr + `,"peer":"evil"}`,
		"peer with text":       denyHdr + `,"peer":"1.2.3.4 x"}`,
		"line too long":        `{"t":"deny","host":"` + long + `","port":443,"reason":"not_allowed"}`,
		"deny without port ok": `{"t":"deny","redacted":true,"port":443,"reason":"bad_request","host":"x"}`,
	} {
		_, err := Decode([]byte(raw))
		s.Require().Error(err, name)
		s.Equal("invalid egress event", err.Error(), name)
	}
}

func (s *ProtocolSuite) TestAckGoldenLines() {
	s.Equal("{\"t\":\"ack\",\"seq\":1,\"verdict\":\"accept\"}\n", string(encodeAck(1, true)))
	s.Equal("{\"t\":\"ack\",\"seq\":2,\"verdict\":\"reject\"}\n", string(encodeAck(2, false)))
	for _, accepted := range []bool{true, false} {
		seq := ^uint64(0)
		raw := encodeAck(seq, accepted)
		s.LessOrEqual(len(raw), MaxLine)
		ev, err := Decode(raw)
		s.Require().NoError(err)
		s.Equal(Event{Kind: KindAck, Seq: seq, Accepted: accepted}, ev)
	}
}

func (s *ProtocolSuite) TestAckAndSequenceFieldsAreStrict() {
	for _, raw := range []string{
		`{"t":"ack","seq":1}`,
		`{"t":"ack","verdict":"accept"}`,
		`{"t":"ack","seq":0,"verdict":"accept"}`,
		`{"t":"ack","seq":-1,"verdict":"accept"}`,
		`{"t":"ack","seq":18446744073709551616,"verdict":"accept"}`,
		`{"t":"ack","seq":1,"seq":2,"verdict":"accept"}`,
		`{"t":"ack","host":"a.example.com","seq":1,"verdict":"accept"}`,
		`{"t":"ack","seq":1,"verdict":"yes"}`,
		`{"t":"ack","seq":1,"verdict":"accept","extra":true}`,
		`{"t":"ack","seq":1,"verdict":"accept","extra":"` + strings.Repeat("a", MaxLine) + `"}`,
		`{"t":"ready","seq":1,"proto":1}`,
		`{"t":"ready","verdict":"accept","proto":1}`,
		`{"t":"allow",` + okHost + `,"port":443}`,
		`{"t":"allow",` + okHost + `,"port":443,"seq":1,"verdict":"accept"}`,
		denyHdr + `,"seq":1}`,
		denyHdr + `,"verdict":"accept"}`,
	} {
		_, err := Decode([]byte(raw))
		s.ErrorIs(err, errInvalid, raw)
	}
}

func (s *ProtocolSuite) TestReadyForAnotherVersionIsAMismatch() {
	for _, raw := range []string{
		readyWithoutVersion,
		readyV1,
		readyWrongVersion,
		`{"t":"ready","proto":18446744073709551615}`,
	} {
		ev, err := Decode([]byte(raw))
		s.Equal(Event{}, ev, raw)
		s.ErrorIs(err, errVersion, raw)
		s.ErrorIs(err, errInvalid, raw)
		s.Equal("invalid egress event", err.Error(), raw)
	}
}

func (s *ProtocolSuite) TestMismatchCarriesTheSidecarVersion() {
	for raw, want := range map[string]uint64{
		readyWithoutVersion: 0,
		readyV1:             1,
		readyWrongVersion:   3,
		`{"t":"ready","proto":18446744073709551615}`: 18446744073709551615,
	} {
		_, err := Decode([]byte(raw))
		var version versionError
		s.Require().ErrorAs(err, &version, raw)
		s.Equal(want, version.proto, raw)
	}
	s.Equal("egress sidecar protocol version is missing but this pool speaks version 2",
		(&MismatchError{}).Error())
	s.Equal("egress sidecar protocol version is 7 but this pool speaks version 2",
		(&MismatchError{Sidecar: 7}).Error())
	s.ErrorIs(&MismatchError{Sidecar: 7}, ErrProtocolMismatch)
}

func (s *ProtocolSuite) TestOnlyACanonicalReadyCanBeAMismatch() {
	for _, raw := range []string{
		`{"t":"ready","proto":0}`,
		readyDuplicateProto,
		readySpacedVersion,
		`{"t":"ready","proto":1,"extra":1}`,
		`{"t":"ready","port":443,"proto":1}`,
		`{"T":"ready","proto":1}`,
		readyV2,
	} {
		_, err := Decode([]byte(raw))
		s.NotErrorIs(err, errVersion, raw)
	}
}

func (s *ProtocolSuite) TestNonCanonicalMismatchReturnsOnlyInvalid() {
	for _, raw := range []string{
		readySpacedVersion,
		readyDuplicateProto,
		`{"proto":1,"t":"ready"}`,
		`{"t":"rea\u0064y","proto":1}`,
		readyV1 + " ",
		readyV1 + "\n\n",
	} {
		ev, err := Decode([]byte(raw))
		s.Equal(Event{}, ev, raw)
		s.Same(errInvalid, err, raw)
		s.ErrorIs(err, errInvalid, raw)
		s.NotErrorIs(err, errVersion, raw)
	}
}

func (s *ProtocolSuite) TestReadyVersionFieldIsStrict() {
	for _, raw := range []string{
		readyWithoutVersion,
		readyWrongVersion,
		`{"t":"ready","proto":0}`,
		`{"t":"ready","proto":null}`,
		`{"t":"ready","proto":"1"}`,
		readyDuplicateProto,
		`{"t":"ack","seq":1,"verdict":"accept","proto":1}`,
		`{"t":"allow",` + okHost + `,"port":443,"seq":1,"proto":1}`,
		denyHdr + `,"proto":1}`,
	} {
		_, err := Decode([]byte(raw))
		s.ErrorIs(err, errInvalid, raw)
	}
}

func (s *ProtocolSuite) TestReadyHealthIsStrict() {
	for _, raw := range []string{
		readyVersionLine,
		readyUnhealthy,
		`{"t":"ready","proto":2,"healthy":null}`,
		`{"t":"ready","proto":2,"healthy":"true"}`,
		`{"t":"ready","proto":2,"healthy":false,"healthy":true}`,
		`{"t":"ready","healthy":true,"proto":2}`,
		`{"t":"ack","seq":1,"verdict":"accept","healthy":true}`,
		`{"t":"allow",` + okHost + `,"port":443,"seq":1,"healthy":true}`,
		denyHdr + `,"healthy":false}`,
	} {
		ev, err := Decode([]byte(raw))
		s.ErrorIs(err, errInvalid, raw)
		s.NotErrorIs(err, errVersion, raw)
		s.Equal(Event{}, ev, raw)
	}
}

func (s *ProtocolSuite) TestTheWorstCaseLineFits() {
	host := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." +
		strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	s.Len(host, 253)
	raw, err := EncodeDenial(egress.Denial{
		Target: egress.Target{Host: host, Port: 65535},
		Reason: egress.ResolveFailed,
		Peer:   netip.MustParseAddr("2001:db8:1111:2222:3333:4444:5555:6666"),
	})
	s.Require().NoError(err)
	s.LessOrEqual(len(raw), MaxLine)
	_, err = Decode(raw)
	s.NoError(err)
	_, err = Decode(raw[:len(raw)-1])
	s.NoError(err)

	padded := strings.TrimSuffix(string(raw), "\n")
	padded += strings.Repeat(" ", MaxLine-1-len(padded))
	s.Len(padded, MaxLine-1)
	ev, err := Decode([]byte(padded))
	s.Equal(Event{}, ev)
	s.Same(errInvalid, err)
}

func (s *ProtocolSuite) TestEncodeKeepsOnlyWhatThePoolWouldAccept() {
	raw, err := EncodeDenial(egress.Denial{
		Target: egress.Target{Host: "A b.COM", Port: 443},
		Reason: egress.NotAllowed,
		Peer:   netip.MustParseAddr("fe80::1%eth0"),
	})
	s.Require().NoError(err)
	s.Equal(`{"t":"deny","redacted":true,"port":443,"reason":"not_allowed"}`+"\n", string(raw))

	raw, err = EncodeDenial(egress.Denial{
		Target: egress.Target{Host: hostA, Port: 443},
		Reason: egress.NotAllowed,
		Peer:   netip.MustParseAddr("::ffff:1.2.3.4"),
	})
	s.Require().NoError(err)
	s.NotContains(string(raw), "peer")

	raw, err = EncodeAllow(egress.Allow{
		Target: egress.Target{Host: hostA, Port: 443}, Rule: egress.RuleAt(MaxRule + 1),
	}, 1)
	s.Require().NoError(err)
	s.NotContains(string(raw), "rule")

	raw, err = EncodeDenial(egress.Denial{
		Target: egress.Target{Host: "", Port: 443}, Reason: egress.BadRequest,
	})
	s.Require().NoError(err)
	s.Contains(string(raw), `"redacted":true`)
}

func (s *ProtocolSuite) TestEncodeRefusesWhatCannotBeRecorded() {
	for name, d := range map[string]egress.Denial{
		"unknown reason": {Target: egress.Target{Host: hostA, Port: 443}, Reason: "made_up"},
		"no reason":      {Target: egress.Target{Host: hostA, Port: 443}},
		"port too big":   {Target: egress.Target{Host: hostA, Port: 70000}, Reason: egress.NotAllowed},
		"negative port":  {Target: egress.Target{Host: hostA, Port: -1}, Reason: egress.NotAllowed},
	} {
		_, err := EncodeDenial(d)
		s.Error(err, name)
	}
	for _, port := range []int{0, -1, 65536} {
		_, err := EncodeAllow(egress.Allow{Target: egress.Target{Host: hostA, Port: port}}, 1)
		s.Error(err, port)
	}
}
