package workspaceaddress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/netstat"
)

const (
	activityLinger   = 30 * time.Second
	retryAfter       = 2 * time.Second
	listeningMaxAge  = 2 * time.Second
	scanBudget       = 10 * time.Second
	listeningCommand = "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null || true"
)

var errRemoved = errors.New("the workspace address was removed")

type endpoint struct {
	record    Record
	connect   func(Purpose) (Conn, error)
	removed   <-chan struct{}
	cancel    context.CancelFunc
	activity  *activityHold
	transport *http.Transport

	dialing sync.Mutex

	mu       sync.Mutex
	conn     Conn
	failed   error
	failedAt time.Time
	closed   bool

	scanning  sync.Mutex
	scanLimit time.Duration
	listening []int
	scannedAt time.Time
}

func newEndpoint(record Record, connect Connector) *endpoint {
	ctx, cancel := context.WithCancel(context.Background())
	e := &endpoint{record: record, removed: ctx.Done(), cancel: cancel, scanLimit: scanBudget}
	e.connect = func(purpose Purpose) (Conn, error) { return connect(ctx, record, purpose) }
	e.activity = &activityHold{
		linger:  activityLinger,
		removed: ctx.Done(),
		open:    func() (hold, error) { return e.connect(Heartbeat) },
	}
	e.transport = &http.Transport{DialContext: e.dial, DisableCompression: true}
	return e
}

func (e *endpoint) connection() (Conn, error) {
	e.dialing.Lock()
	defer e.dialing.Unlock()
	if conn, settled, err := e.current(); settled {
		return conn, err
	}
	conn, err := e.connect(Forwarding)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		if err == nil {
			go func() { _ = conn.Close() }()
		}
		return nil, errRemoved
	}
	e.conn, e.failed, e.failedAt = conn, err, time.Now()
	return conn, err
}

func (e *endpoint) current() (conn Conn, settled bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.closed:
		return nil, true, errRemoved
	case e.conn != nil && alive(e.conn):
		return e.conn, true, nil
	case e.failed != nil && time.Since(e.failedAt) < retryAfter:
		return nil, true, e.failed
	}
	e.conn = nil
	return nil, false, nil
}

func (e *endpoint) dial(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := e.connection()
	if err != nil {
		return nil, err
	}
	return conn.DialContext(ctx, network, address)
}

func (e *endpoint) listeningPorts() ([]int, error) {
	e.scanning.Lock()
	defer e.scanning.Unlock()
	conn, err := e.connection()
	if err != nil {
		return nil, err
	}
	if time.Since(e.scannedAt) < listeningMaxAge {
		return e.listening, nil
	}
	table, err := e.scan(conn)
	if err != nil {
		return nil, err
	}
	e.listening, e.scannedAt = netstat.ListeningPorts(table), time.Now()
	return e.listening, nil
}

type scanResult struct {
	table []byte
	err   error
}

func (e *endpoint) scan(conn Conn) ([]byte, error) {
	done := make(chan scanResult, 1)
	go func() {
		table, err := conn.Output(listeningCommand)
		done <- scanResult{table: table, err: err}
	}()
	select {
	case result := <-done:
		return result.table, result.err
	case <-e.removed:
		return nil, errRemoved
	case <-time.After(e.scanLimit):
		_ = conn.Close()
		return nil, fmt.Errorf("listing ports took more than %s", e.scanLimit)
	}
}

func (e *endpoint) close() {
	e.cancel()
	e.activity.close()
	e.transport.CloseIdleConnections()
	e.mu.Lock()
	e.closed = true
	conn := e.conn
	e.conn = nil
	e.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}
