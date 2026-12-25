package tunnelserver

import (
	"context"
	"io"
	"sync"

	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type recvResult struct {
	frame *tunnel.LifecycleTerminalResponse
	err   error
}

// endedStream models a server that ends the stream with a status: once its
// rejecting frame is sent, Send reports io.EOF and Recv returns the status.
type endedStream struct {
	grpc.ClientStream
	rejectAt int
	rejected error
	results  chan recvResult
	mu       sync.Mutex
	sends    int
}

func (s *endedStream) Send(*tunnel.LifecycleTerminalRequest) error {
	s.mu.Lock()
	s.sends++
	n := s.sends
	s.mu.Unlock()
	if n < s.rejectAt {
		s.results <- recvResult{frame: terminalReadyResponse()}
		return nil
	}
	s.results <- recvResult{err: s.rejected}
	return io.EOF
}

func (s *endedStream) Recv() (*tunnel.LifecycleTerminalResponse, error) {
	r := <-s.results
	return r.frame, r.err
}

func (s *endedStream) CloseSend() error { return nil }

type endedClient struct {
	tunnel.TunnelClient
	stream *endedStream
}

func (c endedClient) LifecycleTerminal(
	context.Context,
	...grpc.CallOption,
) (grpc.BidiStreamingClient[tunnel.LifecycleTerminalRequest, tunnel.LifecycleTerminalResponse], error) {
	return c.stream, nil
}

func terminalReadyResponse() *tunnel.LifecycleTerminalResponse {
	return &tunnel.LifecycleTerminalResponse{
		Frame: &tunnel.LifecycleTerminalResponse_Ready{
			Ready: &tunnel.LifecycleTerminalReady{
				ProtocolVersion: 1,
				Term:            "xterm",
				Rows:            24,
				Columns:         80,
				Input:           true,
			},
		},
	}
}

func (s *terminalSuite) endedClient(rejectAt int) endedClient {
	return endedClient{stream: &endedStream{
		rejectAt: rejectAt,
		rejected: status.Error(codes.FailedPrecondition, "lifecycle terminal unavailable"),
		results:  make(chan recvResult, 4),
	}}
}

func (s *terminalSuite) TestOpenReportsTheServerStatusWhenSendSeesEOF() {
	session, err := OpenLifecycleTerminal(context.Background(), s.endedClient(1), s.req)

	s.Nil(session)
	s.Equal(codes.FailedPrecondition, status.Code(err))
}

func (s *terminalSuite) TestBeginReportsTheServerStatusWhenSendSeesEOF() {
	session, err := OpenLifecycleTerminal(context.Background(), s.endedClient(2), s.req)
	s.Require().NoError(err)

	_, err = session.Begin(
		context.Background(),
		tunnel.TerminalInvocation{ID: "one", Phase: testPostStartCommand},
	)

	s.Equal(codes.FailedPrecondition, status.Code(err))
}
