// Package channel carries egress decisions from the sidecar to the pool over
// one Unix socket per session. The socket says which session a decision
// belongs to, so no line names one. A line is one JSON object with a closed
// set of fields, and the pool checks every value again, so a bad sidecar can
// send the pool nothing but well-formed decisions.
//
// Each connection must report a compatible, healthy ready before sending decisions.
// The pool replies to each allow with an acknowledgement after the sink
// decides. Replies echo the allow's sequence number in wire order and
// carry an accept or reject verdict. Deny and ready have no reply.
//
// The socket is for the sidecar only. Never mount it into the agent's
// container: whoever can connect can send decisions for the session.
package channel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

const (
	// MaxLine is the longest line, newline included.
	MaxLine = 512
	// MaxRule is the largest rule index a line may carry.
	MaxRule = 1<<16 - 1
	maxPort = 65535

	readyProtocol = 2

	kindDeny  = "deny"
	kindAllow = "allow"
	kindReady = "ready"
	kindAck   = "ack"
	accept    = "accept"
	reject    = "reject"
)

// Kind says what a line reports.
type Kind int

const (
	// KindDeny is a refused request.
	KindDeny Kind = iota + 1
	// KindAllow is a tunnel that passed every check.
	KindAllow
	// KindReady says the proxy is listening and the audit sender is healthy.
	KindReady
	// KindAck is the pool's verdict on an allow.
	KindAck
)

// Event is one decoded line. Allow and ack carry Seq, and only ack carries
// Accepted.
type Event struct {
	Kind     Kind
	Denial   egress.Denial
	Allow    egress.Allow
	Seq      uint64
	Accepted bool
}

// ErrProtocolMismatch reports a sidecar whose ready line names a different
// protocol version than this pool speaks. It is a deployment error: the
// sidecar image and the pool come from different builds. A MismatchError names
// both versions and matches this error.
var ErrProtocolMismatch = errors.New("egress sidecar speaks a different protocol version")

// MismatchError is the version a sidecar reported. Sidecar is 0 when its ready
// line named none.
type MismatchError struct{ Sidecar uint64 }

func (e *MismatchError) Error() string {
	sidecar := "missing"
	if e.Sidecar != 0 {
		sidecar = strconv.FormatUint(e.Sidecar, 10)
	}
	return fmt.Sprintf("egress sidecar protocol version is %s but this pool speaks version %d",
		sidecar, readyProtocol)
}

func (e *MismatchError) Is(target error) bool { return target == ErrProtocolMismatch }

// versionError is a ready line that is well formed except for its version. It
// reads as errInvalid, so a caller that logs it still gets the fixed text.
type versionError struct{ proto uint64 }

func (versionError) Error() string { return errInvalid.Error() }

func (versionError) Is(target error) bool {
	_, isVersion := target.(versionError)
	return isVersion || target == errInvalid
}

// errVersion matches any versionError with errors.Is.
var errVersion error = versionError{}

var (
	errInvalid     = errors.New("invalid egress event")
	errUnencodable = errors.New("egress decision cannot be sent")

	// A version-only preface lets strict older pools report a mismatch before
	// they reject the new ready shape. It never marks a current pool ready.
	readyVersionLine = fmt.Sprintf("{\"t\":\"ready\",\"proto\":%d}\n", readyProtocol)
)

type line struct {
	Kind     string `json:"t"`
	Host     string `json:"host,omitempty"`
	Redacted bool   `json:"redacted,omitempty"`
	Port     int    `json:"port,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Peer     string `json:"peer,omitempty"`
	Rule     *int   `json:"rule,omitempty"`
	Seq      uint64 `json:"seq,omitempty"`
	Verdict  string `json:"verdict,omitempty"`
	Proto    uint64 `json:"proto,omitempty"`
	Healthy  *bool  `json:"healthy,omitempty"`
}

// EncodeDenial returns the line for a refusal, newline included. A host the
// pool would not accept is sent as redacted and a peer it would not accept is
// left out.
func EncodeDenial(d egress.Denial) ([]byte, error) {
	if !d.Reason.Valid() || d.Port < 0 || d.Port > maxPort {
		return nil, errUnencodable
	}
	l := line{Kind: kindDeny, Reason: string(d.Reason), Port: d.Port, Peer: peerText(d.Peer)}
	l.Host, l.Redacted = hostFields(d.Target)
	return marshal(l)
}

// EncodeAllow returns the line for an allowed tunnel, newline included.
func EncodeAllow(a egress.Allow, seq uint64) ([]byte, error) {
	if seq == 0 || a.Port < 1 || a.Port > maxPort {
		return nil, errUnencodable
	}
	l := line{Kind: kindAllow, Port: a.Port, Seq: seq}
	l.Host, l.Redacted = hostFields(a.Target)
	if index, ok := a.Rule.Index(); ok && index >= 0 && index <= MaxRule {
		l.Rule = &index
	}
	return marshal(l)
}

func encodeAck(seq uint64, accepted bool) []byte {
	verdict := reject
	if accepted {
		verdict = accept
	}
	out, _ := marshal(line{Kind: kindAck, Seq: seq, Verdict: verdict})
	return out
}

func encodeReady(healthy bool) []byte {
	out, _ := marshal(line{Kind: kindReady, Proto: readyProtocol, Healthy: &healthy})
	return out
}

func marshal(l line) ([]byte, error) {
	out, err := json.Marshal(l)
	if err != nil || len(out)+1 > MaxLine {
		return nil, errUnencodable
	}
	return append(out, '\n'), nil
}

func hostFields(t egress.Target) (string, bool) {
	if t.AddressRedacted || !validHost(t.Host) {
		return "", true
	}
	return t.Host, false
}

func peerText(addr netip.Addr) string {
	if !validPeer(addr) {
		return ""
	}
	return addr.String()
}

// Decode checks one line, with or without its newline. Every error is the
// same fixed text, so a caller can log it without echoing the line.
func Decode(raw []byte) (Event, error) {
	l, raw, err := readLine(raw)
	if err != nil {
		return Event{}, err
	}
	ev, err := decodeLine(l)
	if err != nil && !errors.Is(err, errVersion) {
		return Event{}, err
	}
	if !isCanonical(l, raw) {
		return Event{}, errInvalid
	}
	return ev, err
}

func readLine(raw []byte) (line, []byte, error) {
	raw = bytes.TrimSuffix(raw, []byte("\n"))
	if len(raw) == 0 || len(raw)+1 > MaxLine {
		return line{}, nil, errInvalid
	}
	var l line
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&l) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return line{}, nil, errInvalid
	}
	return l, raw, nil
}

func isCanonical(l line, raw []byte) bool {
	// Only the exact bytes an encoder writes pass, so a duplicate key, a
	// differently cased key, a reordered field or an escaped letter is
	// refused rather than read as something else.
	canon, err := json.Marshal(l)
	return err == nil && bytes.Equal(canon, raw)
}

func decodeLine(l line) (Event, error) {
	switch l.Kind {
	case kindDeny:
		return decodeDeny(l)
	case kindAllow:
		return decodeAllow(l)
	case kindAck:
		return decodeAck(l)
	case kindReady:
		return decodeReady(l)
	}
	return Event{}, errInvalid
}

func decodeReady(l line) (Event, error) {
	if l != (line{Kind: kindReady, Proto: l.Proto, Healthy: l.Healthy}) {
		return Event{}, errInvalid
	}
	if l.Proto != readyProtocol {
		return Event{}, versionError{proto: l.Proto}
	}
	if l.Healthy == nil || !*l.Healthy {
		return Event{}, errInvalid
	}
	return Event{Kind: KindReady}, nil
}

func decodeDeny(l line) (Event, error) {
	target, ok := decodeTarget(l, 0)
	reason := egress.Reason(l.Reason)
	if !ok || l.Rule != nil || !reason.Valid() || l.Seq != 0 {
		return Event{}, errInvalid
	}
	d := egress.Denial{Target: target, Reason: reason}
	if l.Peer != "" {
		peer, err := netip.ParseAddr(l.Peer)
		if err != nil || !canonicalPeer(peer, l.Peer) {
			return Event{}, errInvalid
		}
		d.Peer = peer
	}
	return Event{Kind: KindDeny, Denial: d}, nil
}

func decodeAllow(l line) (Event, error) {
	target, ok := decodeTarget(l, 1)
	if !ok || l.Seq == 0 || l.Reason != "" || l.Peer != "" {
		return Event{}, errInvalid
	}
	a := egress.Allow{Target: target}
	if l.Rule != nil {
		if *l.Rule < 0 || *l.Rule > MaxRule {
			return Event{}, errInvalid
		}
		a.Rule = egress.RuleAt(*l.Rule)
	}
	return Event{Kind: KindAllow, Allow: a, Seq: l.Seq}, nil
}

func decodeAck(l line) (Event, error) {
	if l.Seq == 0 || (l.Verdict != accept && l.Verdict != reject) {
		return Event{}, errInvalid
	}
	if l != (line{Kind: kindAck, Seq: l.Seq, Verdict: l.Verdict}) {
		return Event{}, errInvalid
	}
	return Event{Kind: KindAck, Seq: l.Seq, Accepted: l.Verdict == accept}, nil
}

func decodeTarget(l line, minPort int) (egress.Target, bool) {
	if l.Port < minPort || l.Port > maxPort || l.Verdict != "" || l.Proto != 0 || l.Healthy != nil {
		return egress.Target{}, false
	}
	if l.Redacted {
		return egress.Target{Port: l.Port, AddressRedacted: true}, l.Host == ""
	}
	return egress.Target{Host: l.Host, Port: l.Port}, validHost(l.Host)
}

// validHost accepts the two forms the proxy records: a normalized DNS name,
// or an IP literal in its canonical text with no zone.
func validHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == "" && addr.String() == host
	}
	name, ok := poolconfig.NormalizeHost(host)
	return ok && name == host
}

func canonicalPeer(peer netip.Addr, text string) bool {
	return validPeer(peer) && peer.String() == text
}

func validPeer(addr netip.Addr) bool {
	return addr.IsValid() && addr.Zone() == "" && !addr.Is4In6()
}
