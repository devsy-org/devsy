//go:build !windows

package daemon

import (
	"bytes"
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	streamStdout = "stdout"
	streamStderr = "stderr"
)

type talkingBackend struct {
	Backend
	spoke   chan struct{}
	release chan struct{}
}

func (b talkingBackend) Exec(
	ctx context.Context, _, _ string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	req.Output(streamStdout, []byte("first\n"))
	req.Output(streamStderr, []byte("warning\n"))
	close(b.spoke)
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	req.Output(streamStdout, []byte("last\n"))
	return provider.ExecResult{Stdout: []byte("first\nlast\n"), Stderr: []byte("warning\n")}, nil
}

func TestRunOutputArrivesWhileTheJobRuns(t *testing.T) {
	f := newFixture(t)
	backend := talkingBackend{
		Backend: f.b, spoke: make(chan struct{}), release: make(chan struct{}),
	}
	f.cfg.NewBackend = func(*session.Lock, *channel.Hub) Backend { return backend }
	stop, result := f.start(t, 0)
	_, frames := openRun(t, f, runFrame)
	receive(t, backend.spoke)
	var early []frame
	for len(early) < 2 {
		if got := nextFrame(t, frames); got.Type == streamStdout || got.Type == streamStderr {
			early = append(early, got)
		}
	}
	assert.Equal(t, "first\n", string(early[0].Data))
	assert.Equal(t, streamStderr, early[1].Type)
	close(backend.release)
	var rest bytes.Buffer
	for {
		got := nextFrame(t, frames)
		if got.terminal() {
			require.Equal(t, frameExit, got.Type)
			break
		}
		rest.Write(got.Data)
	}
	assert.Equal(t, "last\n", rest.String())
	stop()
	require.NoError(t, receive(t, result))
}

func TestLiveOutputKeepsOnlyTheNewestBytes(t *testing.T) {
	h := &history{changed: make(chan struct{})}
	h.add(frame{Type: frameAccepted})
	live := &liveOutput{history: h}
	chunk := bytes.Repeat([]byte("x"), maxOutputChunk)
	for range 3 * maxLiveOutput / maxOutputChunk {
		live.write(streamStdout, chunk)
	}
	h.add(frame{Type: frameExit})
	var kept int
	var types []string
	h.follow(t.Context(), func(f frame) error {
		kept += len(f.Data)
		if f.Type != streamStdout {
			types = append(types, f.Type)
		}
		return nil
	})
	assert.Equal(t, maxLiveOutput, kept)
	assert.Equal(t, []string{frameAccepted, frameExit}, types)
	live.finish(provider.ExecResult{Stdout: []byte("tail")})
	assert.Equal(t, maxLiveOutput, h.liveBytes)
}
