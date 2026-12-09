package gateway

import "golang.org/x/crypto/ssh"

func connClosed(c *ssh.Client) bool {
	_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)

	return err != nil
}

func (s *ServerSuite) TestGrantConnectionLimitLeavesOtherGrantsAlone() {
	e := newGatewayEnv(s.T(), func(o *ServerOptions) {
		o.Limits = Limits{
			MaxConnections: 8, MaxConnectionsPerGrant: 2, PreAuthDeadline: longDeadline,
		}
	})
	a, b := e.grant(testUID1), e.grant(testUID2)
	a1 := e.dialGrant(a)
	e.dialGrant(a)
	eventually(s.T(), "two connections of grant a",
		func() bool { return len(e.srv.Connections()) == 2 })

	over, err := e.dial(a.Grant.ID, a.Signer)
	if err == nil {
		defer func() { _ = over.Close() }()
		eventually(s.T(), "third connection of grant a dropped",
			func() bool { return connClosed(over) })
	}
	s.Len(e.srv.Connections(), 2, "the refused connection holds no slot")

	other := e.dialGrant(b)
	eventually(s.T(), "grant b connected",
		func() bool { return len(e.srv.Connections()) == 3 })
	s.False(connClosed(other), "a grant at its limit does not block another grant")

	s.Require().NoError(a1.Close())
	eventually(s.T(), "a slot of grant a freed",
		func() bool { return len(e.srv.Connections()) == 2 })
	again := e.dialGrant(a)
	eventually(s.T(), "grant a connects again after a slot freed",
		func() bool { return len(e.srv.Connections()) == 3 && !connClosed(again) })
}
