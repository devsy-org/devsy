package workspaceaddress

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/localca"
)

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"

	tlsHandshakeByte = 0x16
	authorityDirName = "authority"
)

var errNoCertificate = errors.New("no certificate for this name")

func (r Registry) Authority() localca.Store {
	return localca.Store{Dir: filepath.Join(r.dir, authorityDirName)}
}

func (r Registry) scheme() string {
	if r.Authority().Trusted() {
		return schemeHTTPS
	}
	return schemeHTTP
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return schemeHTTPS
	}
	return schemeHTTP
}

func (r *Router) tlsConfig() *tls.Config {
	issuer := &localca.Issuer{Store: r.registry.Authority()}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name, ok := serverWorkspace(hello.ServerName)
			if !ok {
				return nil, errNoCertificate
			}
			if _, ok := r.registry.Lookup(name); !ok {
				return nil, errNoCertificate
			}
			return issuer.Certificate(name + hostSuffix)
		},
	}
}

func serverWorkspace(serverName string) (string, bool) {
	prefix, ok := strings.CutSuffix(strings.ToLower(serverName), hostSuffix)
	if !ok {
		return "", false
	}
	labels := strings.Split(prefix, ".")
	name := labels[len(labels)-1]
	return name, len(labels) <= 2 && dnsLabel.MatchString(name)
}

type sniffListener struct {
	net.Listener
	config   *tls.Config
	accepted chan net.Conn
	failed   chan error
	closed   <-chan struct{}
	watch    func(net.Conn) (stop func() bool)
	cancel   context.CancelFunc
	start    sync.Once
}

func newSniffListener(inner net.Listener, config *tls.Config) *sniffListener {
	closed, cancel := context.WithCancel(context.Background())
	return &sniffListener{
		Listener: inner,
		config:   config,
		accepted: make(chan net.Conn),
		failed:   make(chan error),
		closed:   closed.Done(),
		watch: func(conn net.Conn) func() bool {
			return context.AfterFunc(closed, func() { _ = conn.Close() })
		},
		cancel: cancel,
	}
}

func (l *sniffListener) Accept() (net.Conn, error) {
	l.start.Do(func() { go l.acceptLoop() })
	select {
	case conn := <-l.accepted:
		return conn, nil
	case err := <-l.failed:
		return nil, err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *sniffListener) Close() error {
	l.cancel()
	return l.Listener.Close()
}

func (l *sniffListener) acceptLoop() {
	for {
		conn, err := l.Listener.Accept()
		if err == nil {
			go l.sniff(conn)
			continue
		}
		select {
		case l.failed <- err:
		case <-l.closed:
			return
		}
	}
}

func (l *sniffListener) sniff(conn net.Conn) {
	stop := l.watch(conn)
	defer stop()
	peeked := &peekedConn{Conn: conn, reader: bufio.NewReader(conn)}
	if err := conn.SetReadDeadline(time.Now().Add(readHeaderTimeout)); err != nil {
		_ = conn.Close()
		return
	}
	first, err := peeked.reader.Peek(1)
	if err != nil || conn.SetReadDeadline(time.Time{}) != nil {
		_ = conn.Close()
		return
	}
	var routed net.Conn = peeked
	if first[0] == tlsHandshakeByte {
		routed = tls.Server(peeked, l.config)
	}
	select {
	case l.accepted <- routed:
	case <-l.closed:
		_ = conn.Close()
	}
}

type peekedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *peekedConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}
