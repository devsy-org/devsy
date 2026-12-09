package gateway

import (
	"io"

	"golang.org/x/crypto/ssh"
)

// refuseChannel answers a channel that has no backend. With a refusal message
// a session shows it on stderr and exits non-zero; anything else is rejected
// with it. Nothing is ever forwarded or run.
func (c *connection) refuseChannel(nc ssh.NewChannel, kind string) {
	msg := c.refusalMessage()
	switch {
	case msg == "":
		_ = nc.Reject(ssh.ConnectionFailed, "backend unavailable")
	case kind == channelSession:
		refuseSession(nc, msg)
	default:
		_ = nc.Reject(ssh.ConnectionFailed, msg)
	}
}

// refuseSession accepts the channel only to tell the guest why nothing will
// run. Setup requests the bridge would forward succeed, so clients get as far
// as the start request. Everything else, including a request that fails its
// payload check, is answered as unsupported.
func refuseSession(nc ssh.NewChannel, msg string) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	defer func() { _ = ch.Close() }()
	for r := range reqs {
		approved := validateSessionRequest(r.Type, r.Payload) == nil
		replyTo(r, approved)
		if !approved || !startRequest(r.Type) {
			continue
		}
		_, _ = io.WriteString(ch.Stderr(), msg+"\r\n")
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
		go ssh.DiscardRequests(reqs)

		return
	}
}
