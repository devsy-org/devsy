package gateway

import (
	"errors"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

const (
	maxTCPIPPayload = 1 << 10
	maxOriginHost   = 255
	maxTCPPort      = 65535
	loopbackV4      = "127.0.0.1"
	loopbackV6      = "::1"
)

// tcpipPayload is the RFC 4254 direct-tcpip channel open payload.
type tcpipPayload struct {
	Host     string
	Port     uint32
	OrigHost string
	OrigPort uint32
}

// parseDirectTCPIP validates a direct-tcpip open request. Only literal
// container loopback targets are accepted, and "localhost" is normalized to
// 127.0.0.1. Origin fields are metadata and never influence the target.
func parseDirectTCPIP(data []byte) (tcpipPayload, error) {
	if len(data) > maxTCPIPPayload {
		return tcpipPayload{}, errors.New("direct-tcpip payload too large")
	}
	var p tcpipPayload
	if err := ssh.Unmarshal(data, &p); err != nil {
		return tcpipPayload{}, err
	}
	host, err := normalizeLoopback(p.Host)
	if err != nil {
		return tcpipPayload{}, err
	}
	if err := checkTCPIPFields(p); err != nil {
		return tcpipPayload{}, err
	}
	p.Host = host

	return p, nil
}

func checkTCPIPFields(p tcpipPayload) error {
	if p.Port == 0 || p.Port > maxTCPPort || p.OrigPort > maxTCPPort {
		return errors.New("port out of range")
	}
	if len(p.OrigHost) > maxOriginHost || !printableASCII(p.OrigHost) {
		return errors.New("invalid origin address")
	}

	return nil
}

func normalizeLoopback(host string) (string, error) {
	switch strings.ToLower(host) {
	case "localhost", loopbackV4:
		return loopbackV4, nil
	case loopbackV6:
		return loopbackV6, nil
	default:
		return "", errors.New("only container loopback targets are allowed")
	}
}

// bridgeDirectTCPIP opens the forwarding channel through the final per-user
// client, so the dial happens inside the container and never on this host.
func bridgeDirectTCPIP(nc ssh.NewChannel, backend channelOpener) {
	p, err := parseDirectTCPIP(nc.ExtraData())
	if err != nil {
		_ = nc.Reject(ssh.Prohibited, "forwarding target not allowed")

		return
	}
	bch, breqs, err := backend.OpenChannel("direct-tcpip", ssh.Marshal(&p))
	if err != nil {
		rejectOpen(nc, err)

		return
	}
	gch, greqs, err := nc.Accept()
	if err != nil {
		_ = bch.Close()

		return
	}
	go ssh.DiscardRequests(greqs)
	go ssh.DiscardRequests(breqs)
	pipeChannels(gch, bch)
}

// pipeChannels copies both directions, keeps half-close semantics and closes
// both channels once each direction finished or one side failed.
func pipeChannels(a, b ssh.Channel) {
	var wg sync.WaitGroup
	var once sync.Once
	closeBoth := func() {
		_ = a.Close()
		_ = b.Close()
	}
	wg.Go(func() {
		if err := copyThenCloseWrite(b, a); err != nil {
			once.Do(closeBoth)
		}
	})
	wg.Go(func() {
		if err := copyThenCloseWrite(a, b); err != nil {
			once.Do(closeBoth)
		}
	})
	wg.Wait()
	once.Do(closeBoth)
}
