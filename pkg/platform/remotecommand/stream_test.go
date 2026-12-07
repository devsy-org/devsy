package remotecommand

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestStreamWrite(t *testing.T) {
	outputErr := errors.New("output write failed")
	closeErr := errors.New("output close failed")
	for _, tt := range []struct {
		name          string
		messageType   int
		payload       []byte
		cancel        bool
		wantErr       error
		wantCloseCode int
	}{
		{
			name:        "output write failure",
			messageType: websocket.BinaryMessage,
			payload:     newDataMessage(StdoutData, []byte("output")).Bytes(),
			wantErr:     outputErr,
		},
		{
			name:          "unexpected disconnect",
			wantCloseCode: websocket.CloseAbnormalClosure,
		},
		{
			name:        "normal websocket close",
			messageType: websocket.CloseMessage,
			payload:     websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		},
		{
			name:   "disconnect after cancellation",
			cancel: true,
		},
		{
			name:        "protocol close returns writer error",
			messageType: websocket.BinaryMessage,
			payload:     newCloseMessage(StdoutClose).Bytes(),
			wantErr:     closeErr,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stream := newTestOutputStream(t, tt.messageType, tt.payload)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				cancel()
			}
			err := stream.Write(ctx, streamErrorWriter{writeErr: outputErr, closeErr: closeErr})
			if tt.wantCloseCode != 0 {
				var closeErr *websocket.CloseError
				require.ErrorAs(t, err, &closeErr)
				require.Equal(t, tt.wantCloseCode, closeErr.Code)
			} else {
				require.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func newTestOutputStream(t *testing.T, messageType int, payload []byte) *Stream {
	t.Helper()
	serverResult := make(chan error, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			defer func() { _ = conn.Close() }()
			if messageType != 0 {
				err = conn.WriteMessage(messageType, payload)
			}
		}
		serverResult <- err
	}
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ws := NewWebsocketConn(conn)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, <-serverResult)
	return NewStream(ws, StdoutData, StdoutClose)
}

type streamErrorWriter struct {
	writeErr error
	closeErr error
}

func (w streamErrorWriter) Write([]byte) (int, error) { return 0, w.writeErr }
func (w streamErrorWriter) Close() error              { return w.closeErr }
