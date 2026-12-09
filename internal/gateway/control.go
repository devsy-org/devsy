package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	maxControlBytes   = 64 << 10
	controlIOTimeout  = 15 * time.Second
	maxControlClients = 8
)

// Control operations.
const (
	OpStatus      = "status"
	OpMutate      = "mutate"
	OpConnections = "connections"
	OpDisconnect  = "disconnect"
)

// ControlRequest is one bounded JSON request on the owner-only control
// transport. It is never served on the public SSH port.
type ControlRequest struct {
	Op           string    `json:"op"`
	GatewayID    string    `json:"gatewayId"`
	Mutation     *Mutation `json:"mutation,omitempty"`
	ConnectionID string    `json:"connectionId,omitempty"`
}

// WorkerInfo is the live state a worker reports.
type WorkerInfo struct {
	GatewayID         string       `json:"gatewayId"`
	LaunchID          string       `json:"launchId,omitempty"`
	Status            WorkerStatus `json:"status"`
	ListenAddress     string       `json:"listenAddress,omitempty"`
	AppliedGeneration uint64       `json:"appliedGeneration"`
	PolicyGeneration  uint64       `json:"policyGeneration"`
	StartedAt         time.Time    `json:"startedAt"`
	Error             string       `json:"error,omitempty"`
}

// ControlResponse answers a ControlRequest.
type ControlResponse struct {
	OK          bool            `json:"ok"`
	Error       string          `json:"error,omitempty"`
	Worker      *WorkerInfo     `json:"worker,omitempty"`
	Result      *MutationResult `json:"result,omitempty"`
	Connections []ConnInfo      `json:"connections,omitempty"`
}

// controlHandler serves decoded requests.
type controlHandler func(ctx context.Context, req ControlRequest) ControlResponse

// controlServer serves requests one per connection.
type controlServer struct {
	ln      net.Listener
	handler controlHandler
	slots   slots
	wg      sync.WaitGroup
}

func newControlServer(ln net.Listener, h controlHandler) *controlServer {
	return &controlServer{ln: ln, handler: h, slots: newSlots(maxControlClients)}
}

func (c *controlServer) serve(ctx context.Context) {
	for {
		conn, err := c.ln.Accept()
		if err != nil {
			return
		}
		if !c.slots.tryAcquire() {
			_ = conn.Close()

			continue
		}
		c.wg.Go(func() {
			defer c.slots.release()
			c.handle(ctx, conn)
		})
	}
}

func (c *controlServer) close() {
	_ = c.ln.Close()
	c.wg.Wait()
}

func (c *controlServer) handle(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(controlIOTimeout))
	var req ControlRequest
	if err := decodeBounded(conn, &req); err != nil {
		writeControl(conn, ControlResponse{Error: "invalid request"})

		return
	}
	writeControl(conn, c.handler(ctx, req))
}

func decodeBounded(r io.Reader, v any) error {
	dec := json.NewDecoder(io.LimitReader(r, maxControlBytes))
	dec.DisallowUnknownFields()

	return dec.Decode(v)
}

func writeControl(w io.Writer, resp ControlResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = w.Write(append(data, '\n'))
}

// callControl sends one request on conn and returns the decoded answer. The
// call ends at the earlier of ctx and the control I/O timeout, and ctx
// cancellation interrupts a read that is already waiting.
func callControl(ctx context.Context, conn net.Conn, req ControlRequest) (ControlResponse, error) {
	defer func() { _ = conn.Close() }()
	deadline := time.Now().Add(controlIOTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	resp, err := exchange(conn, req)
	if err != nil && ctx.Err() != nil {
		return ControlResponse{}, fmt.Errorf("%w: %w", ctx.Err(), err)
	}

	return resp, err
}

func exchange(conn net.Conn, req ControlRequest) (ControlResponse, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return ControlResponse{}, err
	}
	if _, err := conn.Write(data); err != nil {
		return ControlResponse{}, fmt.Errorf("send control request: %w", err)
	}
	var resp ControlResponse
	dec := json.NewDecoder(io.LimitReader(conn, maxControlBytes))
	if err := dec.Decode(&resp); err != nil {
		return ControlResponse{}, fmt.Errorf("read control response: %w", err)
	}
	if !resp.OK && resp.Error == ErrWorkerStopping.Error() {
		return resp, ErrWorkerStopping
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}

	return resp, nil
}
